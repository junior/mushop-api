// This is an example of an agent behind the shop's helper. It answers questions
// in AG-UI, and it shops over MCP like any other agent.
//
// A model chooses the tools. Without one, two rules do.
//
// With the argument "door", the same program is the door to the model. Then the
// agent needs no key and no way to the internet.
package main

import (
	"cmp"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

type agent struct {
	shop  shop
	model model
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	slog.SetLogLoggerLevel(slog.LevelDebug) // what Go itself logs can have a piece of an answer in it
	err := run(os.Args[1:], func(name string) string {
		return strings.TrimSpace(os.Getenv(name)) // a Secret or a file can leave a line break at the end
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run serves the agent, or the door.
func run(args []string, setting func(string) string) error {
	role := "agent"
	if len(args) > 0 {
		role = args[0]
	}
	handler, err := start(role, setting)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cmp.Or(setting("AGENT_LISTEN"), "localhost:8090"))
	if err != nil {
		return fmt.Errorf("AGENT_LISTEN: %w", err)
	}
	slog.Info("the "+role+" is ready", "address", listener.Addr().String(), "model", cmp.Or(setting("MODEL_NAME"), "none"))
	server := http.Server{
		Handler:     handler,
		ReadTimeout: 15 * time.Second,
		ErrorLog:    slog.NewLogLogger(slog.Default().Handler(), slog.LevelError), // a crash is still in the log
	}
	return server.Serve(listener)
}

// start reads the settings of the agent, or of the door. The address that the
// agent gets can be a door without a model behind it, so only the name says
// whether there is one.
func start(role string, setting func(string) string) (http.Handler, error) {
	m := model{strings.TrimSuffix(setting("MODEL_URL"), "/"), setting("MODEL_NAME"), setting("MODEL_KEY"), &http.Client{Timeout: time.Minute}}
	switch {
	case role != "agent" && role != "door":
		return nil, errors.New(`The only argument is "door".`)
	case m.address == "" && m.name != "", role == "door" && m.address != "" && m.name == "":
		return nil, errors.New("Set both MODEL_URL and MODEL_NAME, or neither.")
	case m.address != "" && !strings.HasPrefix(m.address, "http://") && !strings.HasPrefix(m.address, "https://"):
		return nil, errors.New("MODEL_URL has to begin with http:// or https://, without a quotation mark.")
	case role == "door":
		m.client.Timeout = 2 * time.Minute // the shop waits no longer for an answer
		// A redirect would lead to an address that is not in the settings.
		m.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return m.door(), nil
	}
	s := shop{cmp.Or(setting("MUSHOP_MCP"), "http://localhost:8080/api/ucp/mcp"), &http.Client{Timeout: 10 * time.Second}}
	return agent{s, m}.handler(), nil
}

func (a agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{$}", a.answer)
	return mux
}

// answer reads a question, with everything that was said before, and answers
// with a stream of events.
func (a agent) answer(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" { // the shop sends none, and no page may use the model
		http.Error(w, "This agent answers the shop and no pages.", http.StatusForbidden)
		return
	}
	var in struct {
		Thread   string    `json:"threadId"`
		Run      string    `json:"runId"`
		Messages []message `json:"messages"`
	}
	err := json.UnmarshalRead(http.MaxBytesReader(w, r.Body, 64<<10), &in)
	talk := remember(in.Messages)
	if err != nil || in.Thread == "" || in.Run == "" || talk == nil {
		http.Error(w, "Send at most 64 kB of JSON with a threadId, a runId and a question as the last message.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	out := stream{w}
	// The shop waits ten seconds for this one, and the rest can take longer.
	out.send(object{"type": "RUN_STARTED", "threadId": in.Thread, "runId": in.Run, "protocolVersion": "1.0"})
	text, outcome := "", "success"
	tools, err := a.shop.tools(r.Context())
	switch {
	case err != nil:
	case a.model.name == "":
		text, err = a.follow(r.Context(), out, tools, talk)
	default:
		text, outcome, err = a.think(r.Context(), out, tools, talk)
	}
	if err != nil {
		out.send(object{"type": "RUN_ERROR", "message": err.Error()})
		return
	}
	out.say(text)
	out.send(object{"type": "RUN_FINISHED", "threadId": in.Thread, "runId": in.Run, "outcome": object{"type": outcome}})
}

// remember returns what the person and the agent have said, or nil if the last
// message is no question. What the tools have answered is not in it: prices and
// stock can be others by now.
func remember(all []message) []message {
	var talk []message
	for _, m := range all {
		last := len(talk) - 1
		switch {
		case m.Content == "" || m.Role != "user" && m.Role != "assistant":
		case last >= 0 && talk[last].Role == m.Role: // some models insist that the two take turns
			talk[last].Content += "\n" + m.Content
		default:
			talk = append(talk, message{Role: m.Role, Content: m.Content})
		}
	}
	if len(talk) == 0 || talk[len(talk)-1].Role != "user" {
		return nil
	}
	return talk
}

// object is an object in JSON, like an event of AG-UI or the arguments of a tool.
type object = map[string]any

// stream takes an answer to whoever has asked. If they leave, the context of
// their question ends, and that ends all calls.
type stream struct{ w http.ResponseWriter }

func (s stream) send(event object) {
	data, _ := json.Marshal(event, json.Deterministic(true)) // there are only texts in it
	fmt.Fprintf(s.w, "data: %s\n\n", data)
	http.NewResponseController(s.w).Flush()
}

func (s stream) say(text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	id := rand.Text()
	s.send(object{"type": "TEXT_MESSAGE_START", "messageId": id, "role": "assistant"})
	s.send(object{"type": "TEXT_MESSAGE_CONTENT", "messageId": id, "delta": text})
	s.send(object{"type": "TEXT_MESSAGE_END", "messageId": id})
}
