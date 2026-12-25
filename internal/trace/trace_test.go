package trace_test

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/junior/mushop-api/internal/trace"
)

func TestIDsGoOnToTheServices(t *testing.T) {
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	onlyID := http.Header{"X-Request-Id": {"r-1"}}
	all := http.Header{"X-Request-Id": {"r-1"}, "Traceparent": {parent}, "Tracestate": {"a=b"}}
	for _, c := range []struct {
		came, sent http.Header
		trace      string
	}{
		{all, all, "4bf92f3577b34da6a3ce929d0e0e4736"},
		{onlyID, onlyID, ""},
		{http.Header{"Request-Id": {"r-1"}}, onlyID, ""}, // from an agent
		{http.Header{"X-Request-Id": {"r-1"}, "Tracestate": {"a=b"}}, onlyID, ""},
		{http.Header{"X-Request-Id": {"r-1"}, "Traceparent": {parent}, "Tracestate": {"a=\tb"}},
			http.Header{"X-Request-Id": {"r-1"}, "Traceparent": {parent}}, "4bf92f3577b34da6a3ce929d0e0e4736"},
		{http.Header{"X-Request-Id": {"r-1"}, "Traceparent": {parent + "0"}, "Tracestate": {"a=b"}}, onlyID, ""},
	} {
		ids, sent := trace.From(&http.Request{Header: c.came}), http.Header{}
		trace.Send(trace.With(t.Context(), ids), sent)
		if !reflect.DeepEqual(sent, c.sent) || ids.Trace() != c.trace {
			t.Errorf("after %v a service gets %v, and the trace is %q", c.came, sent, ids.Trace())
		}
	}
	sent := http.Header{}
	if trace.Send(t.Context(), sent); len(sent) != 0 {
		t.Errorf("without a request a service gets %v", sent)
	}
}

// An id from outside is written into the log and into headers.
func TestAnIDInAWrongFormIsReplaced(t *testing.T) {
	seen := map[string]bool{}
	for _, id := range []string{"", "two words", "a\nline", strings.Repeat("x", 65)} {
		got := trace.From(&http.Request{Header: http.Header{"X-Request-Id": {id}}}).Request
		if got == id || len(got) < 20 || seen[got] {
			t.Errorf("%q becomes %q", id, got)
		}
		seen[got] = true
	}
}
