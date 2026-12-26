package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
)

const (
	rounds = 8 // how often the model may ask for tools
	most   = 8 // for how many at once
)

// duties are the first thing that the model reads.
const duties = `You are the helper of MuShop, a demo shop for cat products. You help a person to find products and to put a purchase together.
Look for products with the tools. Never make up a product, a price or a link. The tools have prices in US cents: write them in dollars.
Write the id of a product behind its name, like (MU-141). You need it when the person chooses one later.
If the person wants to buy something, make a checkout with the tools, and end your answer with its continue_url.
You cannot order. Only the person can, on the pages of the shop. Never say that something was ordered.
Answer in a few short sentences of plain text, without Markdown, in the language of the person.`

// model is a language model behind an OpenAI-compatible address.
type model struct {
	address, name string
	key           string // can be empty, and never goes into the log
	client        *http.Client
}

// message is a part of the talk, as the model reads and writes it.
type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Wants   []want `json:"tool_calls,omitempty"`
	For     string `json:"tool_call_id,omitzero"` // the wish that a result belongs to
}

// want is a tool that the model wants to use.
type want struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON, if the model gets it right
	} `json:"function"`
}

// think lets the model use tools until it has an answer.
func (a agent) think(ctx context.Context, out stream, tools []tool, talk []message) (text, outcome string, err error) {
	talk = append([]message{{Role: "system", Content: duties}}, talk...)
	link := "" // to the checkout that the model has made
	for range rounds {
		said, err := a.model.ask(ctx, talk, tools)
		if err != nil {
			return "", "", err
		}
		if len(said.Wants) == 0 {
			if !strings.Contains(said.Content, link) { // models forget it, or copy it wrong
				said.Content += "\n" + link
			}
			return said.Content, "success", nil
		}
		out.say(said.Content)
		talk = append(talk, said)
		for _, w := range said.Wants {
			result, _ := a.shop.use(ctx, out, tools, w.Function.Name, w.Function.Arguments)
			talk = append(talk, message{Role: "tool", For: w.ID, Content: result})
			var checkout struct {
				Status string `json:"status"`
				Link   string `json:"continue_url"`
			}
			if json.Unmarshal([]byte(result), &checkout) == nil && checkout.Status != "" {
				link = checkout.Link // empty again if the checkout has ended
			}
		}
	}
	return "I stop here, because this takes too many steps. Ask me for one thing at a time.\n" + link, "cancelled", nil
}

// ask sends the talk to the model. The answer has a text, or tools that the
// model wants to use, or both.
func (m model) ask(ctx context.Context, talk []message, tools []tool) (message, error) {
	list := []object{}
	for _, t := range tools {
		list = append(list, object{"type": "function", "function": object{"name": t.Name, "description": t.About, "parameters": t.Input}})
	}
	header := map[string]string{}
	if m.key != "" {
		header["Authorization"] = "Bearer " + m.key
	}
	var answer struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	err := post(ctx, m.client, m.address+"/chat/completions", header, object{"model": m.name, "messages": talk, "tools": list}, &answer)
	if err == nil && len(answer.Choices) == 0 {
		err = errors.New("there is no message in what comes back")
	}
	if err != nil {
		return message{}, silent(ctx, "model", err)
	}
	said := answer.Choices[0].Message
	said.Role, said.Wants = "assistant", said.Wants[:min(most, len(said.Wants))]
	for i := range said.Wants {
		said.Wants[i].ID, said.Wants[i].Type = cmp.Or(said.Wants[i].ID, rand.Text()), "function"
	}
	return said, nil
}
