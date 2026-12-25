package ucp

import (
	"cmp"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/junior/mushop-api/internal/web"
)

// revisions are the versions of MCP that the door speaks. In the newest, every
// call stands alone. In the others, a client begins with initialize.
var revisions = []string{"2026-07-28", "2025-11-25", "2025-06-18"}

// request is what the door reads from the params of a message.
type request struct {
	Name      string `json:"name"` // of the tool
	Arguments struct {
		Meta struct {
			Agent struct {
				Profile string `json:"profile"`
			} `json:"ucp-agent"`
			Key string `json:"idempotency-key"`
		} `json:"meta"`
		ID       string         `json:"id"`
		Catalog  jsontext.Value `json:"catalog"`
		Checkout jsontext.Value `json:"checkout"`
	} `json:"arguments"`

	Revision string `json:"protocolVersion"` // only in initialize
	Meta     struct {
		Revision     string         `json:"io.modelcontextprotocol/protocolVersion"`
		Capabilities jsontext.Value `json:"io.modelcontextprotocol/clientCapabilities"`
	} `json:"_meta"`
}

// fault is an error in the form of JSON-RPC.
type fault struct {
	status int    // over HTTP
	Number int    `json:"code"`
	Text   string `json:"message"`
	Data   any    `json:"data,omitzero"`
}

func (f *fault) Error() string { return f.Text }

func bad(number int, text string) *fault {
	return &fault{status: http.StatusBadRequest, Number: number, Text: text}
}

// The numbers of the faults come from JSON-RPC, from MCP (the two in the
// middle) and from UCP (the last two).
const (
	notJSON         = -32700
	notACall        = -32600
	unknownMethod   = -32601
	wrongParams     = -32602
	internal        = -32603
	wrongHeaders    = -32020
	unknownRevision = -32022
	notServed       = -32000
	noProfile       = -32001
)

// mcp answers one message. There are no sessions and no streams.
func (d *Door) mcp(w http.ResponseWriter, r *http.Request) error {
	body, err := web.Body(r)
	if err != nil {
		return err
	}
	var m struct {
		ID     jsontext.Value `json:"id"`
		Method string         `json:"method"`
		Params jsontext.Value `json:"params"`
	}
	err = json.Unmarshal(body, &m)
	kind := m.ID.Kind()
	switch {
	case !jsontext.Value(body).IsValid():
		return fail(w, nil, bad(notJSON, "The body is not JSON."))
	case err != nil || m.Method == "" || m.ID != nil && kind != '"' && kind != '0':
		return fail(w, nil, bad(notACall, "The body is not one call in the form of JSON-RPC."))
	case m.ID == nil: // nobody waits for an answer
		w.WriteHeader(http.StatusAccepted)
		return nil
	}
	var q request
	var result any
	if len(m.Params) > 0 {
		err = read(m.Params, &q)
	}
	if err == nil {
		if f := q.check(m.Method, r.Header); f != nil {
			return fail(w, m.ID, f)
		}
		result, err = d.serve(r, m.Method, q)
	}
	if err == nil {
		return web.JSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
	f, ok := errors.AsType[*fault](err)
	if !ok {
		f = translate(refused(w, r, err))
	}
	if r.Header.Get("MCP-Protocol-Version") != revisions[0] {
		// UCP wants a status here that says the same as the fault. But a very
		// common client for the older revisions then drops its connection, and the
		// model never learns what it has to correct.
		f.status = http.StatusOK
	}
	return fail(w, m.ID, f)
}

func fail(w http.ResponseWriter, id jsontext.Value, f *fault) error {
	return web.JSON(w, f.status, map[string]any{"jsonrpc": "2.0", "id": id, "error": f})
}

// translate gives a refusal the number that UCP has for it.
func translate(no *refusal) *fault {
	f := &fault{no.status, notServed, no.Text, no}
	switch {
	case no.Code == "invalid_profile_url":
		f.Number = noProfile
	case no.status == http.StatusBadRequest:
		f.Number = wrongParams
	case no.status == http.StatusInternalServerError:
		f.Number = internal
	}
	return f
}

// check makes sure that a call follows a revision that the door speaks.
func (q request) check(method string, h http.Header) *fault {
	// A gateway in front of the shop may have a rule about one of these headers.
	// If one comes twice, it may have looked at the other. Joined, two never say
	// the same as the body.
	get := func(name string) string { return strings.Join(h.Values(name), ", ") }
	header, name := get("MCP-Protocol-Version"), get("Mcp-Name")
	encoded := "=?base64?" + base64.StdEncoding.EncodeToString([]byte(q.Name)) + "?="
	differ := bad(wrongHeaders, "The headers MCP-Protocol-Version, Mcp-Method and Mcp-Name must say the same as the body.")
	switch revision := cmp.Or(q.Meta.Revision, header); {
	case method == "initialize" && q.Meta.Revision == "": // the client does not know the revision yet
		return nil
	case revision == "":
		return bad(wrongHeaders, "The header MCP-Protocol-Version is missing. A client that is not sure can send 2025-11-25.")
	case header != revision:
		return differ
	case !slices.Contains(revisions, revision):
		f := bad(unknownRevision, "This shop does not speak this revision of MCP.")
		f.Data = map[string]any{"supported": revisions, "requested": revision}
		return f
	case revision != revisions[0]:
		return nil
	case q.Meta.Revision == "" || q.Meta.Capabilities == nil:
		return bad(wrongParams, "_meta must have io.modelcontextprotocol/protocolVersion and io.modelcontextprotocol/clientCapabilities.")
	case get("Mcp-Method") != method || method == "tools/call" && name != q.Name && name != encoded:
		return differ
	}
	return nil
}

func (d *Door) serve(r *http.Request, method string, q request) (any, error) {
	address, known := d.address.Of(r)
	me := map[string]any{"name": "mushop", "title": "MuShop", "version": d.version}
	older := q.Meta.Revision == ""
	switch {
	case older && method == "initialize":
		revision := revisions[1]
		if slices.Contains(revisions[1:], q.Revision) {
			revision = q.Revision
		}
		return map[string]any{
			"protocolVersion": revision, "capabilities": map[string]any{"tools": struct{}{}},
			"serverInfo": me, "instructions": instructions(address),
		}, nil
	case older && method == "ping":
		return struct{}{}, nil
	}

	// The newest revision demands these two in every result. The others allow
	// them.
	result := map[string]any{"resultType": "complete", "_meta": map[string]any{"io.modelcontextprotocol/serverInfo": me}}
	switch method {
	case "server/discover":
		result["supportedVersions"] = revisions
		result["capabilities"] = map[string]any{"tools": struct{}{}}
		result["instructions"] = instructions(address)
	case "tools/list":
		var tools []tool
		for _, op := range operations {
			tools = append(tools, op.tool(address+guestPath))
		}
		result["tools"] = tools
	case "tools/call":
		i := slices.IndexFunc(operations, func(op operation) bool { return op.name == q.Name })
		if i < 0 {
			return nil, bad(wrongParams, "There is no such tool. The method tools/list shows all of them.")
		}
		op, args := operations[i], q.Arguments
		c := call{protocol: "mcp", shop: address, known: known, profile: args.Meta.Agent.Profile, key: args.Meta.Key, body: args.Checkout}
		if op.part() == "catalog" {
			c.body = args.Catalog
		}
		if op.hasID() {
			c.id = args.ID
		}
		a, err := d.run(r.Context(), op, c)
		if err != nil {
			return nil, err
		}
		// Some clients read only the one, some only the other.
		result["content"] = []any{map[string]any{"type": "text", "text": string(a.body)}}
		result["structuredContent"] = a.body
		return result, nil
	default:
		return nil, &fault{status: http.StatusNotFound, Number: unknownMethod, Text: "This shop does not know this method."}
	}
	result["ttlMs"], result["cacheScope"] = 300_000, "public"
	return result, nil
}

// instructions tell the model behind an agent how this shop works.
func instructions(address string) string {
	return `MuShop is a demo shop for cat products. Nothing is charged and nothing is shipped. Tell this to the person.
In the arguments of every tool, meta["ucp-agent"].profile must be ` + address + guestPath + `
You cannot order. create_checkout gives you a continue_url. Show this link to the person: there they put the list into their own cart, sign in or register, and order. get_checkout tells you later whether they did.
All amounts are in US cents. There is no tax, and there are no sizes or colors to choose.`
}
