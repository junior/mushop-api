package ucp_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/web"
)

// meta is what the newest revision wants to see in every call.
const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func TestMessagesOverMCP(t *testing.T) {
	a := newAgent(t, sample.New())
	product := `{"meta":{"ucp-agent":{"profile":"` + guest + `"}},"catalog":{"id":"MU-141"}}`
	for _, test := range []struct {
		name   string
		header string // the revision, the method and the tool, as far as they are sent
		body   string
		status int
		want   string // a part of the answer
	}{
		{"old: initialize", "", `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"a","version":"1"}}}`, 200, `"protocolVersion":"2025-06-18"`},
		{"old: initialize for a revision from later", "", `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2030-01-01"}}`, 200, `"protocolVersion":"2025-11-25"`},
		{"old: a notification", older, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, ``},
		{"old: ping", older, `{"jsonrpc":"2.0","id":"p","method":"ping"}`, 200, `{"id":"p","jsonrpc":"2.0","result":{}}`},
		{"old: the list", older, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 200, `"name":"create_checkout"`},
		{"old: a call", older, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_product","arguments":` + product + `}}`, 200, `"structuredContent":{"ucp":`},
		{"old: an unknown method", older, `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, 200, `"code":-32601`},
		{"old: an unknown tool", older, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"place_order"}}`, 200, `"code":-32602`},
		{"no revision", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 400, `"code":-32020`},
		{"a revision that is too old", "2024-11-05", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 400, `"data":{"requested":"2024-11-05","supported":["2026-07-28","2025-11-25","2025-06-18"]}`},

		{"new: discover", newest + " server/discover", `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}`, 200, `"supportedVersions":["2026-07-28","2025-11-25","2025-06-18"]`},
		{"new: the list", newest + " tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}`, 200, `"cacheScope":"public","resultType":"complete"`},
		{"new: a call", newest + " tools/call get_product", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + meta + `,"name":"get_product","arguments":` + product + `}}`, 200, `"io.modelcontextprotocol/serverInfo":{"name":"mushop"`},
		{"new: the name in another form", newest + " tools/call =?base64?Z2V0X3Byb2R1Y3Q=?=", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + meta + `,"name":"get_product","arguments":` + product + `}}`, 200, `"structuredContent":{"ucp":`},
		{"new: another tool in the header", newest + " tools/call search_catalog", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + meta + `,"name":"get_product","arguments":` + product + `}}`, 400, `"code":-32020`},
		{"new: another method in the header", newest + " tools/list", `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}`, 400, `"code":-32020`},
		{"new: another revision in the header", older + " tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}`, 400, `"code":-32020`},
		{"new: a revision from later in the header", "2030-01-01 tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}`, 400, `"code":-32020`},
		{"new: initialize is gone", newest + " initialize", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` + meta + `}}`, 404, `"code":-32601`},
		{"new: ping is gone", newest + " ping", `{"jsonrpc":"2.0","id":1,"method":"ping","params":{` + meta + `}}`, 404, `"code":-32601`},
		{"new: only the header", newest + " tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 400, `"code":-32602`},
		{"new: no capabilities", newest + " tools/list", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`, 400, `"code":-32602`},
		{"new: an unknown method", newest + " resources/list", `{"jsonrpc":"2.0","id":1,"method":"resources/list","params":{` + meta + `}}`, 404, `"code":-32601`},

		{"not JSON", older, `{"jsonrpc"`, 400, `{"error":{"code":-32700,"message":"The body is not JSON."},"id":null,"jsonrpc":"2.0"}`},
		{"nothing", older, ``, 400, `"code":-32700`},
		{"a list", older, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, 400, `"code":-32600`},
		{"no method", older, `{"jsonrpc":"2.0","id":1}`, 400, `"code":-32600`},
		{"an id that is none", older, `{"jsonrpc":"2.0","id":{},"method":"ping"}`, 400, `"code":-32600`},
		{"an empty id", older, `{"jsonrpc":"2.0","id":null,"method":"ping"}`, 400, `"code":-32600`},
		{"a wrong type", older, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_product","arguments":[]}}`, 200, `"content":"The value at /arguments must be an object."}},"id":5`},
	} {
		var header []string
		for i, value := range strings.Fields(test.header) {
			header = append(header, []string{"MCP-Protocol-Version", "Mcp-Method", "Mcp-Name"}[i], value)
		}
		if status, body := a.send("POST", "/api/ucp/mcp", test.body, header...); status != test.status || !strings.Contains(body, test.want) || test.want == "" && body != "" {
			t.Errorf("%s: got %d %s\nwant %d %s", test.name, status, body, test.status, test.want)
		}
	}
	if status, _ := a.send("GET", "/api/ucp/mcp", ""); status != http.StatusMethodNotAllowed {
		t.Errorf("GET gives %d", status)
	}
}

// A gateway in front of the shop can have a rule for a tool or for an address.
// There must be no second way to say the same.
func TestARuleOfAGatewayHolds(t *testing.T) {
	a := newAgent(t, sample.New())
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}`
	right := []string{"MCP-Protocol-Version", newest, "Mcp-Method", "tools/list"}
	if status, body := a.send("POST", "/api/ucp/mcp", body, right...); status != http.StatusOK {
		t.Errorf("the right headers give %d %s", status, body)
	}
	for _, more := range [][]string{{"MCP-Protocol-Version", older}, {"Mcp-Method", "tools/call"}} {
		if status, answer := a.send("POST", "/api/ucp/mcp", body, append(right, more...)...); status != http.StatusBadRequest {
			t.Errorf("%s twice gives %d %s", more[0], status, answer)
		}
	}
	body = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + meta + `,"name":"get_product","arguments":{}}}`
	if status, answer := a.send("POST", "/api/ucp/mcp", body, "MCP-Protocol-Version", newest, "Mcp-Method", "tools/call", "Mcp-Name", "get_product", "Mcp-Name", "search_catalog"); !strings.Contains(answer, "-32020") {
		t.Errorf("two names of a tool give %d %s", status, answer)
	}
	for _, path := range []string{"/api/%75cp/mcp", "/api/ucp/checkout%2Dsessions", "/api/%75cp/guest-profile.json"} {
		for _, method := range []string{"GET", "POST"} {
			if status, answer := a.send(method, path, body, right...); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
				t.Errorf("%s %s gives %d %s", method, path, status, answer)
			}
		}
	}
}

func TestChangesOverMCPNeedAnIDAndAKey(t *testing.T) {
	a := newAgent(t, sample.New())
	a.mcp = newest
	made := a.call(call{do: "create_checkout", id: "a_mine", body: oneBowl})
	if made.ID == "a_mine" || made.ID == "" {
		t.Fatalf("a new checkout has the id %q", made.ID)
	}
	for _, wrong := range []call{
		{do: "update_checkout", body: oneBowl},
		{do: "get_checkout"},
		{do: "complete_checkout", id: made.ID},
		{do: "cancel_checkout", id: made.ID},
	} {
		if got := a.call(wrong); got.status != http.StatusBadRequest || got.Number != -32602 {
			t.Errorf("%s: got %d %s", wrong.do, got.status, got.raw)
		}
	}
	if got := a.call(call{do: "get_checkout", id: made.ID}); got.Status != "requires_escalation" {
		t.Errorf("it is %q now", got.Status)
	}
	a.mcp = "" // over HTTP, UCP demands no key
	if got := a.call(call{do: "cancel_checkout", id: made.ID}); got.Status != "canceled" {
		t.Errorf("without a key over HTTP: got %d %s", got.status, got.raw)
	}
}

// The list of tools goes into the prompt of a model. There, a text that is the
// same as before costs less.
func TestTheToolsAreAlwaysTheSame(t *testing.T) {
	a := newAgent(t, sample.New())
	list := func() string {
		_, body := a.send("POST", "/api/ucp/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", older)
		return body
	}
	first := list()
	for range 5 {
		if list() != first {
			t.Fatal("the list has changed")
		}
	}
	var tools struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties struct {
						Meta struct {
							Properties map[string]any
							Required   []string
						}
					}
					Required []string
				}
				Annotations struct{ ReadOnlyHint, DestructiveHint bool }
			}
		}
	}
	a.decode(first, &tools)
	if len(tools.Result.Tools) != len(routes) {
		t.Fatalf("there are %d tools", len(tools.Result.Tools))
	}
	for _, tool := range tools.Result.Tools {
		posts := !strings.HasPrefix(routes[tool.Name], "GET ") && !strings.Contains(routes[tool.Name], "/catalog/")
		_, key := tool.InputSchema.Properties.Meta.Properties["idempotency-key"]
		final := tool.Name == "complete_checkout" || tool.Name == "cancel_checkout"
		if key != posts || slices.Contains(tool.InputSchema.Properties.Meta.Required, "idempotency-key") != final {
			t.Errorf("%s: got %+v", tool.Name, tool)
		}
		fills := tool.Name == "create_checkout" || tool.Name == "update_checkout"
		if slices.Contains(tool.InputSchema.Required, "checkout") != fills {
			t.Errorf("%s: got %+v", tool.Name, tool)
		}
		changes := posts && tool.Name != "complete_checkout"
		if hasID := strings.Contains(routes[tool.Name], "ID"); slices.Contains(tool.InputSchema.Required, "id") != hasID ||
			tool.Annotations.ReadOnlyHint == changes || tool.Annotations.DestructiveHint != (hasID && changes) {
			t.Errorf("%s: got %+v", tool.Name, tool)
		}
	}
}

func TestProfiles(t *testing.T) {
	a := newAgent(t, sample.New())
	for path, wanted := range map[string][]string{
		"/.well-known/ucp":            {`"endpoint": "` + address + `/api/ucp"`, `"endpoint": "` + address + `/api/ucp/mcp"`, `"dev.ucp.shopping.checkout"`, `"payment_handlers": {}`},
		"/api/ucp/guest-profile.json": {`"dev.ucp.shopping.catalog.search"`, `"version": "2026-08-25"`},
	} {
		r := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		a.door.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatalf("%s: got %d %v", path, w.Code, w.Header())
		}
		for _, part := range wanted {
			if !strings.Contains(w.Body.String(), part) {
				t.Errorf("%s has no %s in %s", path, part, w.Body)
			}
		}
		if status, _ := a.send("GET", path, "", "If-None-Match", w.Header().Get("ETag")); status != http.StatusNotModified {
			t.Errorf("%s: asked again, it gives %d", path, status)
		}
	}
}

func TestLinksNeedAnAddress(t *testing.T) {
	a := agent{t: t, door: door(sample.New(), web.Address{}, false)}
	for host, want := range map[string]int{"localhost:8080": http.StatusCreated, "mushop-api.shop.svc:8080": http.StatusServiceUnavailable} {
		send := func(path, body string) (int, string) {
			r := httptest.NewRequest("POST", "http://"+host+path, strings.NewReader(body))
			r.Header.Set("UCP-Agent", `profile="http://`+host+`/api/ucp/guest-profile.json"`)
			w := httptest.NewRecorder()
			a.door.ServeHTTP(w, r)
			return w.Code, w.Body.String()
		}
		if status, body := send("/api/ucp/checkout-sessions", oneBowl); status != want || status != http.StatusCreated && !strings.Contains(body, "MUSHOP_PUBLIC_URL") {
			t.Errorf("%s: got %d %s", host, status, body)
		}
		if status, body := send("/api/ucp/catalog/search", `{"query":"feeder"}`); status != http.StatusOK || strings.Contains(body, "product.html") {
			t.Errorf("%s: a search gives %d %s", host, status, body)
		}
		if _, body := send("/api/ucp/catalog/product", `{"id":"nothing"}`); strings.Contains(body, "continue_url") != (want == http.StatusCreated) {
			t.Errorf("%s: no product gives %s", host, body)
		}
	}
}
