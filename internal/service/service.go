// Package service lets services answer parts of the shop, over HTTP with JSON.
//
// It has both sides: Use asks a service, and Routes answers like one. Over the
// wire go the types of package shop. docs/services.md is for people who write a
// service of their own.
package service

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/trace"
	"github.com/junior/mushop-api/internal/web"
)

const (
	quick   = 2 * time.Second // how long the shop waits for most answers
	slow    = 5 * time.Second // and for those that are more work
	maxJSON = 4 << 20         // bytes, for an answer and for a request
)

// Use replaces the parts of a shop that services answer.
func Use(s *shop.Shop, services map[string]*url.URL, metrics *web.Metrics) {
	for part, address := range services {
		connect := func() *remote { return &remote{part, address.String(), newClient(), metrics} }
		switch part {
		case "catalogue":
			// A picture holds its connection for as long as the line of the visitor
			// needs. That must not keep others from finding products.
			s.Catalogue = catalogue{products: connect(), pictures: connect()}
		case "cart":
			s.Carts = carts{connect()}
		case "customer":
			s.Customers = customers{connect()}
		case "order":
			s.Orders = orders{connect()}
		}
	}
}

func newClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		// There is no proxy: the one in the environment is for the internet, and
		// passwords go through here.
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: quick}).DialContext,
			TLSHandshakeTimeout:    quick, // like dialing, it goes on when its call has ended
			MaxConnsPerHost:        64,
			MaxIdleConnsPerHost:    64,
			IdleConnTimeout:        4 * time.Second, // many servers close an unused connection after five
			MaxResponseHeaderBytes: 64 << 10,
		},
	}
}

// remote is a service that answers one part of the shop.
type remote struct {
	part    string
	address string
	client  *http.Client
	metrics *web.Metrics
}

// call is one question to a service.
type call struct {
	what   string // like "GET /carts/{id}", because the log must not have the id
	id     string
	query  url.Values
	body   any
	stream bool // the caller reads the body of a good answer
}

// patience says how long the shop waits for an answer, both tries together, and
// how often it asks.
func (r *remote) patience(c call) (limit time.Duration, tries int) {
	switch {
	case r.part == "customer":
		return slow, 1 // to register again only says that the name is taken
	case strings.HasPrefix(c.what, "PUT"):
		return quick, 1 // to save a cart again only says that it has changed
	case strings.HasPrefix(c.what, "POST"):
		return slow, 2 // the same cart gives the same order
	}
	return quick, 2
}

// ask sends a call and returns the answer, if check finds nothing wrong with it.
func ask[T any](ctx context.Context, r *remote, c call, check func(T) error) (T, error) {
	limit, tries := r.patience(c)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var answer T
	_, data, err := r.send(ctx, c, tries)
	if err == nil {
		err = read(data, &answer)
	}
	if err == nil {
		err = check(answer)
	}
	if err = r.report(ctx, c, err); err != nil {
		return *new(T), err
	}
	return answer, nil
}

// send sends a call, and again if the connection failed or if something in
// front of the service says that it is away. A refusal is a *shop.Problem.
func (r *remote) send(ctx context.Context, c call, tries int) (res *http.Response, data []byte, err error) {
	if strings.Contains(c.what, "{id}") && !shop.ValidID(c.id) {
		return nil, nil, notFound() // with "../orders" for example it is another address
	}
	var body []byte
	if c.body != nil {
		if body, err = json.Marshal(c.body); err != nil {
			return nil, nil, errors.New("the question cannot be written as JSON")
		}
	}
	for range tries {
		res, data, err = r.try(ctx, c, body)
		if err == nil && !slices.Contains([]int{502, 503, 504}, res.StatusCode) {
			break
		}
	}
	switch {
	case err != nil:
		return nil, nil, err
	case len(data) > maxJSON:
		return nil, nil, errTooLarge
	case res.StatusCode/100 != 2:
		return nil, nil, refusal(c.what, res.StatusCode, data)
	}
	return res, data, nil
}

// try sends a call once.
func (r *remote) try(ctx context.Context, c call, body []byte) (*http.Response, []byte, error) {
	method, path, _ := strings.Cut(c.what, " ")
	address := r.address + strings.Replace(path, "{id}", c.id, 1)
	if q := c.query.Encode(); q != "" {
		address += "?" + q
	}
	req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return nil, nil, web.Reason(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	trace.Send(ctx, req.Header)
	res, err := r.client.Do(req)
	if err != nil {
		return nil, nil, web.Reason(err)
	}
	if c.stream && res.StatusCode/100 == 2 {
		return res, nil, nil
	}
	defer res.Body.Close()
	if res.StatusCode < 200 {
		// The connection is for another protocol now, and no time limit ends that.
		return nil, nil, errors.New("the service does not want to speak HTTP")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil {
		return nil, nil, web.Reason(err)
	}
	return res, data, nil
}

// read reads JSON. The error of the decoder can repeat a part of the answer, so
// only the place goes into the log, like "/products/3/price".
func read(data []byte, v any) error {
	err := json.Unmarshal(data, v)
	if e, ok := errors.AsType[*json.SemanticError](err); ok {
		return fmt.Errorf("the answer has the wrong form at %q", e.JSONPointer)
	}
	return want(err == nil, "the answer is not JSON")
}

// refusals are the kinds of problems that a call can end with. Every call can
// also end with unavailable.
var refusals = map[string][]shop.Kind{
	"GET /products":                  {shop.Invalid},
	"GET /images/{id}":               {shop.NotFound},
	"PUT /carts/{id}":                {shop.Invalid, shop.Changed},
	"POST /customers":                {shop.Invalid, shop.NameTaken},
	"POST /sign-in":                  {shop.WrongLogin},
	"GET /customers/{id}":            {shop.NotFound},
	"PUT /customers/{id}/address":    {shop.Invalid, shop.NotFound},
	"DELETE /customers/{id}/address": {shop.NotFound},
	"PUT /customers/{id}/card":       {shop.Invalid, shop.NotFound},
	"DELETE /customers/{id}/card":    {shop.NotFound},
	"POST /orders":                   {shop.Invalid, shop.CardRefused, shop.CartClosed, shop.SoldOut},
	"GET /orders/{id}":               {shop.NotFound},
}

// refusal reads why a service did not do something. The rules of the shop go by
// the kind, so one that does not belong to the call counts as no answer.
func refusal(what string, status int, data []byte) error {
	var in struct {
		shop.Problem
		Detail string `json:"detail"`
	}
	err := read(data, &in)
	if err != nil || in.Kind != shop.Unavailable && !slices.Contains(refusals[what], in.Kind) {
		return fmt.Errorf("status %d without a kind of problem that this call can end with", status)
	}
	p := &shop.Problem{Kind: in.Kind, Message: cmp.Or(in.Message, in.Detail, "This did not work. Try again."), Product: in.Product}
	if p.Kind == shop.Unavailable {
		p.Cause = fmt.Errorf("status %d", status)
	}
	return p
}

var errTooLarge = errors.New("the answer is too large")

// names are the parts in words for people.
var names = map[string]string{"catalogue": "The catalogue", "cart": "The cart", "customer": "The customer desk", "order": "The order desk"}

// report counts a call and makes a problem of the shop out of what went wrong.
func (r *remote) report(ctx context.Context, c call, err error) error {
	result := "ok"
	if err != nil {
		p, ok := errors.AsType[*shop.Problem](err)
		switch {
		case !ok:
			p = &shop.Problem{Kind: shop.Unavailable, Message: names[r.part] + " does not answer. Try again in a moment.", Cause: err}
		case r.part == "customer" && p.Kind == shop.NotFound:
			p = &shop.Problem{Kind: shop.SignedOut, Message: "Sign in again. The shop does not know you any more."}
		}
		if p.Cause != nil {
			p.Cause = fmt.Errorf("%s: %s: %w", r.part, c.what, p.Cause)
		}
		err, result = p, string(p.Kind)
	}
	if context.Cause(ctx) != context.Canceled { // a visitor who left says nothing about the service
		r.metrics.Count("mushop_service_calls_total", "part", r.part, "result", result)
	}
	return err
}
