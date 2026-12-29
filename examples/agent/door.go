package main

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// door is the way to the model for an agent that has no key. An agent reads what
// strangers write, so it is better off without the key and without a way to
// anything else. The door only checks which model is asked.
func (m model) door() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /chat/completions", m.pass)
	return mux
}

func (m model) pass(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Header.Get("Origin") != "": // an agent sends none, and no page may use the model
		http.Error(w, "This door is for agents and not for pages.", http.StatusForbidden)
		return
	case m.address == "":
		http.Error(w, "There is no model. Set MODEL_URL and MODEL_NAME.", http.StatusServiceUnavailable)
		return
	}
	question, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil {
		http.Error(w, "Send at most 8 MB.", http.StatusRequestEntityTooLarge)
		return
	}
	var asked map[string]jsontext.Value
	if json.Unmarshal(question, &asked, jsontext.AllowInvalidUTF8(true)) != nil {
		slog.Warn("the question of the agent is no JSON")
		http.Error(w, "Send a question in JSON.", http.StatusBadRequest)
		return
	}
	if !m.fits(asked) { // the key may open other models, too, and they can cost more
		slog.Warn("the agent asks for another model than MODEL_NAME")
		http.Error(w, "This door leads only to the model in MODEL_NAME.", http.StatusForbidden)
		return
	}
	answer, err := m.send(r.Context(), question)
	if err != nil {
		http.Error(w, silent(r.Context(), "model", err).Error(), http.StatusBadGateway)
		return
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		slog.Warn("the model refuses", "status", answer.StatusCode)
	}
	w.Header().Set("Content-Type", answer.Header.Get("Content-Type"))
	w.WriteHeader(answer.StatusCode)
	if _, err := io.Copy(atOnce{w}, answer.Body); err != nil {
		silent(r.Context(), "model", err)
		panic(http.ErrAbortHandler) // otherwise half an answer looks like a whole one
	}
}

// fits says whether a question is for this model and for no other. Some providers
// take more names in a list, and some take "Model" for "model".
func (m model) fits(question map[string]jsontext.Value) bool {
	var name string
	if json.Unmarshal(question["model"], &name) != nil || name != m.name {
		return false
	}
	for key := range question {
		if strings.EqualFold(key, "models") || strings.EqualFold(key, "fallbacks") || key != "model" && strings.EqualFold(key, "model") {
			return false
		}
	}
	return true
}

// send puts the key into a question. Nothing else goes along, like a cookie or
// another key.
func (m model) send(ctx context.Context, question []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.address+"/chat/completions", bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	return m.client.Do(req)
}

// atOnce hands on each piece as soon as it is there, because an answer can be a
// stream.
type atOnce struct{ w http.ResponseWriter }

func (a atOnce) Write(piece []byte) (int, error) {
	n, err := a.w.Write(piece)
	http.NewResponseController(a.w).Flush()
	return n, err
}
