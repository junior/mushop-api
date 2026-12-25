// Package helper is the shop's helper. A question comes with everything that
// was said before, and the answer is a stream of events. Both have the form of
// AG-UI 1.0.
//
// There is no AI in this program. It passes the talk on to an agent, or a few
// rules answer.
package helper

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net/http"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// talk is a question and everything before it. The page keeps it, and sends all
// of it each time.
type talk struct {
	Thread   string    `json:"threadId"`
	Run      string    `json:"runId"`
	Messages []message `json:"messages"`
}

type message struct {
	Role    string         `json:"role"`
	Content jsontext.Value `json:"content"`
}

// text returns what was written. It can come in parts, and parts without a text
// do not count.
func (m message) text() string {
	var text string
	if json.Unmarshal(m.Content, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	json.Unmarshal(m.Content, &parts) // what is no list has no text
	for _, part := range parts {
		text += part.Text + "\n"
	}
	return text
}

// read returns the talk, and the body as it came.
func read(r *http.Request) (talk, []byte, error) {
	var t talk
	body, err := web.Body(r)
	if err != nil {
		return t, nil, err
	}
	if err := json.Unmarshal(body, &t, jsontext.AllowInvalidUTF8(true)); err != nil || t.Thread == "" || t.Run == "" || len(t.Messages) == 0 {
		return t, nil, &shop.Problem{Kind: shop.Invalid, Message: "The helper needs JSON with a threadId, a runId and at least one message."}
	}
	for _, m := range t.Messages {
		if m.Role == "system" || m.Role == "developer" { // a model takes their word for that of whoever runs the agent
			return t, nil, &shop.Problem{Kind: shop.Invalid, Message: "A visitor cannot send messages with the role " + m.Role + "."}
		}
	}
	return t, body, nil
}

// event is one step of an answer, as AG-UI writes it.
type event map[string]any

// begin says that a stream follows. After that, only an event can tell what went
// wrong.
func begin(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no") // a proxy must not collect the events
}

// send writes one event, and it leaves at once.
func send(w http.ResponseWriter, event any) error {
	// An agent may cut its text in the middle of an emoji. Each half passes as it came.
	data, err := json.Marshal(event, json.Deterministic(true), jsontext.AllowInvalidUTF8(true), jsontext.PreserveRawStrings(true))
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}
