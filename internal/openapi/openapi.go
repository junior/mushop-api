// Package openapi compares what a program answers with what an OpenAPI file
// says. Only tests use it.
//
// It knows the words that the files in the folder api use. Any other word is an
// error, so that no rule for a header or a body is silently unchecked. A field
// that the file does not name is an error as well.
package openapi

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"math"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// File is what an OpenAPI file says.
type File struct {
	Tags   map[string]string // the tag of every call, by pattern, like "GET /api/cart/{id}"
	Unseen sync.Map          // the answers that Check has not met yet, like "GET /api/cart 200"

	calls   map[string]call // by pattern
	mux     *http.ServeMux  // finds the pattern for a request, as the program does
	headers map[string]bool // every header that the file names
}

type document struct {
	Version    string                               `json:"openapi"`
	Info       map[string]any                       `json:"info"`
	Servers    []map[string]string                  `json:"servers"`
	Security   []map[string][]string                `json:"security"`
	Paths      map[string]map[string]call           `json:"paths"`
	Components map[string]map[string]jsontext.Value `json:"components"`
}

type call struct {
	ID         string                `json:"operationId"`
	Summary    string                `json:"summary"`
	Tags       []string              `json:"tags"`
	Security   []map[string][]string `json:"security"`
	Parameters []value               `json:"parameters"`
	Request    message               `json:"requestBody"`
	Answers    map[string]message    `json:"responses"` // by status
}

// message is a request or an answer.
type message struct {
	Description string           `json:"description"`
	Required    bool             `json:"required"`
	Headers     map[string]value `json:"headers"`
	Content     map[string]value `json:"content"` // by type
}

// value is a parameter, a header or a body.
type value struct {
	Name        string  `json:"name"`
	In          string  `json:"in"`
	Description string  `json:"description"`
	Required    bool    `json:"required"`
	Schema      *schema `json:"schema"` // nil for a picture
}

type schema struct {
	Description string             `json:"description"`
	Type        any                `json:"type"` // a name or a list of names
	Properties  map[string]*schema `json:"properties"`
	Required    []string           `json:"required"`
	Items       *schema            `json:"items"`
	Enum        []string           `json:"enum"`
	Pattern     *regexp.Regexp     `json:"pattern"`
	MinLength   int                `json:"minLength"`
	Minimum     *float64           `json:"minimum"`
	Maximum     *float64           `json:"maximum"`
}

// reference stands for a component. A description next to it is for people.
var reference = regexp.MustCompile(`\{"\$ref": "#/components/(\w+)/(\w+)"(, "description": "[^"]*")?\}`)

// Open reads a file.
func Open(name string) (*File, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var first, all document
	if err := json.Unmarshal(data, &first); err != nil {
		return nil, err
	}
	for range 9 { // a component can have references too
		data = reference.ReplaceAllFunc(data, func(found []byte) []byte {
			to := reference.FindSubmatch(found)
			return first.Components[string(to[1])][string(to[2])]
		})
	}
	if err := json.Unmarshal(data, &all, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	f := &File{Tags: map[string]string{}, calls: map[string]call{}, mux: http.NewServeMux(), headers: map[string]bool{}}
	for path, methods := range all.Paths {
		for method, c := range methods {
			pattern := strings.ToUpper(method) + " " + path
			f.Tags[pattern], f.calls[pattern] = strings.Join(c.Tags, ","), c
			f.mux.Handle(pattern, http.NotFoundHandler())
			for status, answer := range c.Answers {
				f.Unseen.Store(pattern+" "+status, true)
				for header := range answer.Headers {
					f.headers[header] = true
				}
			}
		}
	}
	return f, nil
}

// Check compares an answer with the file, and what was sent as well, unless the
// answer says that this was wrong.
func (f *File) Check(got *http.Response, sent, body []byte) error {
	r, status := got.Request, strconv.Itoa(got.StatusCode)
	_, pattern := f.mux.Handler(r)
	c := f.calls[pattern]
	want, known := c.Answers[status]
	if !known {
		return fmt.Errorf("the file has no answer %s to %s %s", status, r.Method, r.URL.Path)
	}
	if err := f.compare(want, got.Header, body); err != nil {
		return fmt.Errorf("%s %s: %w", pattern, status, err)
	}
	f.Unseen.Delete(pattern + " " + status)
	if got.StatusCode == http.StatusBadRequest || got.StatusCode == http.StatusRequestEntityTooLarge {
		return nil
	}
	for name := range r.URL.Query() {
		if !slices.ContainsFunc(c.Parameters, func(p value) bool { return p.In == "query" && p.Name == name }) {
			return fmt.Errorf("%s: the file has no parameter %s", pattern, name)
		}
	}
	if err := f.compare(c.Request, r.Header, sent); err != nil {
		return fmt.Errorf("sent to %s: %w", pattern, err)
	}
	return nil
}

func (f *File) compare(m message, h http.Header, body []byte) error {
	for name := range f.headers {
		got, want := h.Get(name), m.Headers[name]
		if got == "" && want.Required || got != "" && want.Schema.check(name, got) != nil {
			return fmt.Errorf("the header %s should not be %q", name, got)
		}
	}
	kind := h.Get("Content-Type")
	content, known := m.Content[kind]
	switch {
	case m.Content == nil && len(body) == 0, known && content.Schema == nil:
		return nil
	case !known:
		return fmt.Errorf("the file has no body of the type %q", kind)
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return err
	}
	return content.Schema.check("the body", v)
}

// types says what Go makes of the types of JSON.
var types = map[any]string{
	"null": "<nil>", "boolean": "bool", "string": "string", "integer": "float64", "number": "float64",
	"array": "[]interface {}", "object": "map[string]interface {}",
}

// check compares a value with its schema. At is the place of the value.
func (s *schema) check(at string, v any) error {
	if s == nil {
		return fmt.Errorf("the file does not know %s", at)
	}
	allowed, several := s.Type.([]any)
	if !several {
		allowed = []any{s.Type}
	}
	ok := slices.ContainsFunc(allowed, func(name any) bool { return types[name] == fmt.Sprintf("%T", v) })
	switch v := v.(type) {
	case string:
		ok = ok && len(v) >= s.MinLength && (s.Enum == nil || slices.Contains(s.Enum, v)) && (s.Pattern == nil || s.Pattern.MatchString(v))
	case float64:
		ok = ok && (s.Type != "integer" || v == math.Trunc(v)) && (s.Minimum == nil || v >= *s.Minimum) && (s.Maximum == nil || v <= *s.Maximum)
	case []any:
		for i, item := range v {
			if err := s.Items.check(fmt.Sprintf("%s[%d]", at, i), item); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, name := range s.Required {
			if _, there := v[name]; !there {
				return fmt.Errorf("%s has no %s", at, name)
			}
		}
		for name, field := range v {
			if err := s.Properties[name].check(at+"."+name, field); err != nil {
				return err
			}
		}
	}
	if !ok {
		return fmt.Errorf("%s should not be %v", at, v)
	}
	return nil
}
