package helper

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/junior/mushop-api/internal/trace"
	"github.com/junior/mushop-api/internal/web"
)

// What one agent may take from the shop.
const (
	atOnce   = 4                // answers under way, for everybody together
	toBegin  = 10 * time.Second // until the first event is there
	toFinish = 2 * time.Minute  // until the last one is
	longest  = 8 << 20          // bytes in one answer, as some frameworks send a kilobyte for every word
	largest  = 1 << 20          // bytes in one line, which mostly is a whole event
)

// Agent passes the talk on to an agent that speaks AG-UI, at most runs a day.
// The day begins at midnight UTC.
//
// The agent shops at /api/ucp/mcp like any other, and its answer ends with a
// link for the person. It gets the talk and nothing else about the visitor.
func Agent(agent *url.URL, runs int) web.Handler {
	return passOn(agent, runs, http.DefaultTransport)
}

func passOn(agent *url.URL, runs int, network http.RoundTripper) web.Handler {
	busy, today := make(chan struct{}, atOnce), &day{}
	return func(w http.ResponseWriter, r *http.Request) error {
		_, body, err := read(r)
		if err != nil {
			return err
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			web.Refuse(w, http.StatusTooManyRequests, "The helper is talking to several people. Try again in a minute.")
			return nil
		}
		if !today.take(runs) {
			web.Refuse(w, http.StatusTooManyRequests, "The helper has answered as many questions as it may today. Try again tomorrow.")
			return nil
		}
		begun, err := relay(w, r, agent, body, network)
		if err == nil || r.Context().Err() != nil { // everything is said, or nobody listens any more
			return nil
		}
		slog.WarnContext(r.Context(), "the helper's agent failed", "error", err)
		if !begun {
			web.Refuse(w, http.StatusBadGateway, "The helper does not answer. Try again later.")
			return nil
		}
		message := "The helper could not finish its answer. Try again later."
		if errors.Is(err, context.DeadlineExceeded) {
			message = "The helper took too long. Try again with a simpler question."
		}
		send(w, event{"type": "RUN_ERROR", "message": message, "code": "helper_unavailable"})
		return nil
	}
}

// relay asks the agent and hands on each event as soon as it is there. It says
// whether the visitor has got any, and what was wrong with the agent.
func relay(w http.ResponseWriter, r *http.Request, agent *url.URL, body []byte, network http.RoundTripper) (begun bool, err error) {
	ctx, hangUp := context.WithCancelCause(r.Context())
	defer hangUp(nil)
	end := time.Now().Add(toFinish)
	slow := time.AfterFunc(toBegin, func() { hangUp(context.DeadlineExceeded) })
	defer slow.Stop()
	// The server allows an answer less time than that. The five seconds are for
	// the last event.
	http.NewResponseController(w).SetWriteDeadline(end.Add(5 * time.Second))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, agent.String(), bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Accept-Encoding", "identity") // compressed events would arrive in lumps
	trace.Send(ctx, req.Header)
	resp, err := network.RoundTrip(req) // follows no redirect, a client would
	if err != nil {
		return false, web.Reason(err)
	}
	defer resp.Body.Close()
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || kind != "text/event-stream" {
		return false, fmt.Errorf("it answers with status %d and %q", resp.StatusCode, kind)
	}

	var data jsontext.Value // of the event that is being read
	lines := bufio.NewScanner(io.LimitReader(&source{resp.Body, func() {
		if begun {
			http.NewResponseController(w).Flush()
		}
	}}, longest))
	lines.Buffer(nil, largest)
	for lines.Scan() {
		if part, ok := bytes.CutPrefix(lines.Bytes(), []byte("data:")); ok {
			data = append(data, bytes.TrimSpace(part)...)
			continue
		}
		if len(lines.Bytes()) > 0 || data == nil { // an empty line ends an event, and one without data does not count
			continue
		}
		var is struct {
			Type    string         `json:"type"`
			Message jsontext.Value `json:"message"`
		}
		switch err := json.Unmarshal(data, &is, jsontext.AllowInvalidUTF8(true)); {
		case err != nil || is.Type == "":
			return begun, cmp.Or(err, errors.New("it sends an event without a type"))
		case is.Type == "RUN_ERROR":
			return begun, fmt.Errorf("it reports %.200s", is.Message)
		case !begun && is.Type != "RUN_STARTED":
			return false, fmt.Errorf("it begins with %.40q and not with RUN_STARTED", is.Type)
		case !begun:
			begun = true
			slow.Reset(time.Until(end))
			begin(w)
		}
		if send(w, data) != nil || is.Type == "RUN_FINISHED" {
			return true, nil // the visitor has left, or the answer is complete
		}
		data = nil
	}
	if err := lines.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return begun, web.Reason(err)
	}
	return begun, errors.New("its answer has no end, or is too long")
}

// source is what an agent sends. A read can wait for more, so before it
// everything that is there leaves for the visitor. Events that come together
// leave together, so a browser has less to do.
type source struct {
	io.Reader
	flush func()
}

func (s *source) Read(p []byte) (int, error) {
	s.flush()
	return s.Reader.Read(p)
}

// day counts what was used on one day.
type day struct {
	mu     sync.Mutex
	number int64
	used   int
}

// take reports whether there is one more for today.
func (d *day) take(most int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if today := time.Now().Unix() / (24 * 60 * 60); d.number != today {
		d.number, d.used = today, 0
	}
	if d.used >= most {
		return false
	}
	d.used++
	return true
}
