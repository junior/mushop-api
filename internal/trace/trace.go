// Package trace carries the ids of a request from the caller to the services
// behind the shop, so that all of them can be found in the logs together.
package trace

import (
	"cmp"
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"regexp"
)

// IDs name a request.
type IDs struct {
	Request string // X-Request-Id
	Parent  string // traceparent (W3C Trace Context), empty if the caller sent none
	State   string // tracestate, only together with Parent
}

type key struct{}

var (
	requestID   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	traceparent = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)
	tracestate  = regexp.MustCompile(`^[\x20-\x7e]{1,512}$`)
)

// From returns the ids that came with a request. A request without an id gets a
// new one, and ids in a wrong form are left out.
func From(r *http.Request) IDs {
	ids := IDs{Request: cmp.Or(r.Header.Get("X-Request-Id"), r.Header.Get("Request-Id"))} // UCP has the second name
	if !requestID.MatchString(ids.Request) {
		ids.Request = rand.Text()
	}
	if p := r.Header.Get("Traceparent"); traceparent.MatchString(p) {
		ids.Parent = p
		if s := r.Header.Get("Tracestate"); tracestate.MatchString(s) {
			ids.State = s
		}
	}
	return ids
}

// Trace returns the id of the whole trace, or nothing.
func (i IDs) Trace() string {
	if i.Parent == "" {
		return ""
	}
	return i.Parent[3:35]
}

// With returns a context that carries the ids.
func With(ctx context.Context, ids IDs) context.Context { return context.WithValue(ctx, key{}, ids) }

// of returns the ids in a context.
func of(ctx context.Context) IDs {
	ids, _ := ctx.Value(key{}).(IDs)
	return ids
}

// Log adds the ids to every line that is written while a request is answered.
type Log struct{ slog.Handler }

func (l Log) Handle(ctx context.Context, line slog.Record) error {
	ids := of(ctx)
	if ids.Request != "" {
		line.AddAttrs(slog.String("request", ids.Request))
	}
	if t := ids.Trace(); t != "" {
		line.AddAttrs(slog.String("trace", t))
	}
	return l.Handler.Handle(ctx, line)
}

// Send puts the ids into a request to a service.
func Send(ctx context.Context, h http.Header) {
	ids := of(ctx)
	for name, value := range map[string]string{"X-Request-Id": ids.Request, "Traceparent": ids.Parent, "Tracestate": ids.State} {
		if value != "" {
			h.Set(name, value)
		}
	}
}
