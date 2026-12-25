package openapi_test

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/junior/mushop-api/internal/openapi"
)

const storefront = "../../api/storefront.openapi.json"

func TestEveryWrongAnswerIsFound(t *testing.T) {
	file := must(openapi.Open(storefront))
	check := func(call, sent, answer string) error {
		method, address, _ := strings.Cut(call, " ")
		r := httptest.NewRequest(method, address, nil)
		r.Header.Set("Content-Type", "application/json")
		got := must(http.ReadResponse(bufio.NewReader(strings.NewReader(answer)), r))
		return file.Check(got, []byte(sent), must(io.ReadAll(got.Body)))
	}
	const (
		line = `{"id":"a","itemId":"a","quantity":1,"unitPrice":7.25}`
		cart = "HTTP/1.1 200 OK\nContent-Type: application/json\nSet-Cookie: mushop=a; Path=/; Max-Age=1; HttpOnly; SameSite=Lax\n\n[" + line + "]"
		away = "HTTP/1.1 503 Service Unavailable\nContent-Type: application/problem+json\nRetry-After: 5\n\n" +
			`{"title":"Service Unavailable","status":503,"detail":"Wait.","kind":"unavailable","message":"Wait."}`
		refused = "HTTP/1.1 400 Bad Request\nContent-Type: application/problem+json\n\n" +
			`{"title":"Bad Request","status":400,"detail":"No.","kind":"invalid","message":"No."}`
		added = "HTTP/1.1 201 Created\n\n"
	)
	for _, c := range []struct{ answer, old, new string }{
		{cart, "", ""},
		{cart, "200 OK", "202 Accepted"},
		{cart, "/json", "/xml"},
		{cart, "HttpOnly; ", ""},
		{cart, "\n\n", "\nETag: a\n\n"},
		{cart, `"quantity":1`, `"quantity":0`},
		{cart, `"quantity":1`, `"quantity":100`},
		{cart, `"quantity":1`, `"quantity":1.5`},
		{cart, `"quantity":1`, `"quantity":"1"`},
		{cart, `"quantity":1`, `"quantity":null`},
		{cart, `"quantity":1`, `"quantity":1,"more":1`},
		{cart, `"quantity":1,`, ``},
		{cart, line, `null`},
		{cart, "[" + line + "]", `null`},
		{cart, "[" + line + "]", line},
		{cart, "[" + line + "]", ``},
		{away, "", ""},
		{away, "Retry-After: 5\n", ""},
		{away, `"unavailable"`, `"tired"`},
		{away, `"message":"Wait."`, `"message":""`},
	} {
		err := check("GET /api/cart", "", strings.Replace(c.answer, c.old, c.new, 1))
		if wrong := c.old != ""; wrong != (err != nil) {
			t.Errorf("%q instead of %q: %v", c.new, c.old, err)
		}
	}
	for _, c := range []struct {
		wrong              bool
		call, sent, answer string
	}{
		{false, "POST /api/cart", `{"id":"a"}`, added},
		{true, "POST /api/cart", `{"product":"a"}`, added},
		{true, "POST /api/cart", `{"product":"a"}`, away},
		{false, "POST /api/cart", `{"product":"a"}`, refused},
		{true, "POST /api/cart", ``, added},
		{true, "POST /api/cart?id=a", `{"id":"a"}`, added},
		{true, "POST /api/carts", `{"id":"a"}`, added},
	} {
		if err := check(c.call, c.sent, c.answer); c.wrong != (err != nil) {
			t.Errorf("%s with %q and the answer %q: %v", c.call, c.sent, c.answer, err)
		}
	}
}

func TestWordsThatNobodyChecksAreRefused(t *testing.T) {
	text := string(must(os.ReadFile(storefront)))
	for old, new := range map[string]string{
		`"minimum"`:       `"exclusiveMinimum"`,
		`"summary"`:       `"deprecated"`,
		`schemas/Address`: `schemas/Adress`,
	} {
		name := filepath.Join(t.TempDir(), "changed.json")
		if err := os.WriteFile(name, []byte(strings.Replace(text, old, new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openapi.Open(name); err == nil {
			t.Errorf("%s in the file is no error", new)
		}
	}
}
