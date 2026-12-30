package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"uuid"
)

// revision is the version of MCP that this client speaks. In it, every call
// stands alone, and nothing has to be opened first.
const revision = "2026-07-28"

// shop is the shop, as a client of MCP sees it. All errors are sentences that a
// person or a model can read.
type shop struct {
	address string
	client  *http.Client
}

// tool is something that an agent can do in the shop.
type tool struct {
	Name  string `json:"name"`
	About string `json:"description"`
	Input object `json:"inputSchema"`
	Hints struct {
		Reads bool `json:"readOnlyHint"`
	} `json:"annotations"`

	profile string
}

// tools asks the shop which tools there are.
//
// Every tool wants an argument "meta" that says which agent this is. Its default
// is a profile that all agents can use. The program fills that in, so it takes
// the argument out of the tools, and the model never sees it.
func (s shop) tools(ctx context.Context) ([]tool, error) {
	var list struct {
		Tools []tool `json:"tools"`
	}
	if err := s.call(ctx, "tools/list", "", object{}, &list); err != nil {
		return nil, err
	}
	for i, t := range list.Tools {
		var profile any = t.Input
		for _, name := range []string{"properties", "meta", "properties", "ucp-agent", "properties", "profile", "default"} {
			parent, _ := profile.(object)
			profile = parent[name]
		}
		list.Tools[i].profile, _ = profile.(string)
		if properties, ok := t.Input["properties"].(object); ok {
			delete(properties, "meta")
		}
		if required, ok := t.Input["required"].([]any); ok {
			t.Input["required"] = slices.DeleteFunc(required, func(name any) bool { return name == "meta" })
		}
	}
	return list.Tools, nil
}

// use calls a tool and shows that in the answer. If it does not work, the text
// says why, so that a model can correct itself.
func (s shop) use(ctx context.Context, out stream, tools []tool, name, arguments string) (string, error) {
	id := rand.Text()
	arguments = cmp.Or(arguments, "{}") // some models leave them out
	out.send(object{"type": "TOOL_CALL_START", "toolCallId": id, "toolCallName": name})
	out.send(object{"type": "TOOL_CALL_ARGS", "toolCallId": id, "delta": arguments})
	out.send(object{"type": "TOOL_CALL_END", "toolCallId": id})
	text, err := s.try(ctx, tools, name, arguments)
	if err != nil {
		data, _ := json.Marshal(object{"error": err.Error()})
		text = string(data)
	}
	// The page shows this and sends it back with every later question, so the
	// beginning has to do.
	out.send(object{"type": "TOOL_CALL_RESULT", "messageId": rand.Text(), "toolCallId": id, "role": "tool", "content": fmt.Sprintf("%.2000s", text)})
	return text, err
}

func (s shop) try(ctx context.Context, tools []tool, name, arguments string) (string, error) {
	i := slices.IndexFunc(tools, func(t tool) bool { return t.Name == name })
	if i < 0 {
		return "", errors.New("There is no such tool.")
	}
	var args object
	if json.Unmarshal([]byte(arguments), &args) != nil || args == nil {
		return "", errors.New("The arguments must be a JSON object.")
	}
	meta := object{"ucp-agent": object{"profile": tools[i].profile}}
	if !tools[i].Hints.Reads {
		meta["idempotency-key"] = uuid.New().String() // every change has its own
	}
	args["meta"] = meta // also if the model has written something there
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	err := s.call(ctx, "tools/call", name, object{"arguments": args}, &result)
	text := ""
	for _, part := range result.Content {
		text += part.Text
	}
	return text, err
}

// call sends one call of MCP. The headers repeat what is in the body, for
// whatever stands between here and the shop and reads no bodies.
func (s shop) call(ctx context.Context, method, name string, params object, result any) error {
	header := map[string]string{
		"Accept":               "application/json, text/event-stream",
		"MCP-Protocol-Version": revision,
		"Mcp-Method":           method,
	}
	if name != "" {
		header["Mcp-Name"], params["name"] = name, name
	}
	params["_meta"] = object{
		"io.modelcontextprotocol/protocolVersion":    revision,
		"io.modelcontextprotocol/clientInfo":         object{"name": "mushop-example-agent", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": object{},
	}
	var answer struct {
		Result jsontext.Value `json:"result"`
		Error  struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	err := post(ctx, s.client, s.address, header, object{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}, &answer)
	if answer.Error.Message != "" {
		return errors.New(answer.Error.Message) // the shop says what is wrong with the call
	}
	if err == nil && json.Unmarshal(answer.Result, result) != nil {
		err = errors.New("the result has the wrong form")
	}
	if err != nil {
		return silent(ctx, "shop", err)
	}
	return nil
}

// silent writes down why the shop or the model does not answer, mostly without
// where they are, and returns a sentence for the person.
func silent(ctx context.Context, who string, reason error) error {
	if e, ok := errors.AsType[*net.DNSError](reason); ok {
		reason = errors.New(e.Err) // like "no such host"
	} else if e, ok := errors.AsType[*net.OpError](reason); ok {
		reason = e.Err // like "connection refused"
	} else if e, ok := errors.AsType[*url.Error](reason); ok {
		reason = e.Err
	}
	text, _, _ := strings.Cut(reason.Error(), `"`) // what Go quotes is a piece of the answer
	if ctx.Err() == nil {                          // otherwise the person has left
		slog.Warn("the "+who+" does not answer", "error", text)
	}
	return errors.New("The " + who + " does not answer. Try again later.")
}

// post sends JSON, to the shop or to the model, and reads at most a megabyte.
func post(ctx context.Context, client *http.Client, address string, header map[string]string, question, answer any) error {
	body, err := json.Marshal(question)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for name, value := range header {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		// The shop may answer with a stream. The last event is the answer, and
		// others before it only say how far it is.
		_, data, _ = bytes.CutLast(append([]byte("\n"), data...), []byte("\ndata:"))
	}
	if json.Unmarshal(data, answer) != nil || res.StatusCode != http.StatusOK {
		return fmt.Errorf("what comes back does not fit: status %d, %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	return nil
}
