package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const help = `I found nothing for that. I have no model, only two rules. Say for example "find a brush under 15 dollars", and then "I take the first one".`

var (
	choice = regexp.MustCompile(`(?i)\b(?:take|cart|first|second|third)\b`)
	asked  = regexp.MustCompile(`(?i)\?|\b(?:how|what|when|where|which|why)\b|^(?:is|are|do|does|did|should)\b`)
	polite = regexp.MustCompile(`(?i)^(?:can|could|may) (?:i|we) (?:please )?(?:have|take|get) the (?:first|second|third)(?: one)?(?:,? please)?\W*$`)
	limit  = regexp.MustCompile(`(?i)(?:under|below|less than|up to) \$?(\d{1,6})(?: dollars)?`)
)

// follow answers by two rules. "I take the second one" is about the last search
// and makes a checkout. Every other sentence is a search, but not "Should I take
// it?", which is about that search as well.
func (a agent) follow(ctx context.Context, out stream, tools []tool, talk []message) (string, error) {
	search, question := "", talk[len(talk)-1].Content
	for _, m := range talk {
		if m.Role == "user" && !choice.MatchString(m.Content) {
			search = m.Content
		}
	}
	chosen := choice.MatchString(question)
	if search == "" || chosen && asked.MatchString(question) && !polite.MatchString(question) {
		return help, nil
	}
	catalog := object{"query": strings.TrimSpace(limit.ReplaceAllString(search, "")), "pagination": object{"limit": 3}}
	if m := limit.FindStringSubmatch(search); m != nil {
		dollars, _ := strconv.Atoi(m[1])
		catalog["filters"] = object{"price": object{"max": 100 * dollars}}
	}
	n := max(0, slices.IndexFunc([]string{"first", "second", "third"}, func(place string) bool { return strings.Contains(strings.ToLower(question), place) }))
	found, err := a.get(ctx, out, tools, "search_catalog", object{"catalog": catalog})
	if err != nil || n >= len(found.Products) {
		return help, err
	}
	if !chosen {
		text := "I found this:\n"
		for i, p := range found.Products {
			cents := p.Price.Min.Amount
			text += fmt.Sprintf("%d. %s, $%d.%02d\n", i+1, p.Title, cents/100, cents%100)
		}
		return text + "To have one on a list, say for example: I take the first one", nil
	}
	p := found.Products[n]
	lines := []object{{"item": object{"id": p.ID}, "quantity": 1}}
	made, err := a.get(ctx, out, tools, "create_checkout", object{"checkout": object{"line_items": lines}})
	if made.Status == "requires_escalation" { // a person has to go on
		return "I made a list with " + p.Title + ". Nothing is ordered yet. You can put it into your cart here: " + made.Link, nil
	}
	text := "I cannot make a list with " + p.Title + "."
	for _, m := range made.Messages {
		text += " " + m.Content
	}
	return text, err
}

// result is what the rules read in the answers of the shop.
type result struct {
	Products []struct {
		ID, Title string
		Price     struct{ Min struct{ Amount int } } `json:"price_range"`
	}
	Status   string
	Link     string `json:"continue_url"`
	Messages []struct{ Content string }
}

func (a agent) get(ctx context.Context, out stream, tools []tool, name string, arguments object) (result, error) {
	var r result
	data, _ := json.Marshal(arguments, json.Deterministic(true)) // there are only texts and numbers in it
	text, err := a.shop.use(ctx, out, tools, name, string(data))
	if err == nil && json.Unmarshal([]byte(text), &r, json.MatchCaseInsensitiveNames(true)) != nil {
		err = silent(ctx, "shop", errors.New("the result has the wrong form"))
	}
	return r, err
}
