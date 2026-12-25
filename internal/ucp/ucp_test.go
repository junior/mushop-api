package ucp_test

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/ucp"
	"github.com/junior/mushop-api/internal/web"
)

const (
	address = "https://shop.example.com"
	guest   = address + "/api/ucp/guest-profile.json"
	soldOut = "MU-162"
	few     = "MU-302" // two left
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	m.Run()
}

// agent calls the shop, over HTTP or over MCP.
type agent struct {
	t    *testing.T
	door http.Handler
	mcp  string // the revision of MCP, or nothing for HTTP
}

func newAgent(t *testing.T, s ucp.Shop) agent {
	t.Helper()
	at, err := url.Parse(address)
	must(t, err)
	return agent{t: t, door: door(s, web.Address{Set: at}, true)}
}

func door(s ucp.Shop, address web.Address, pages bool) http.Handler {
	mux := http.NewServeMux()
	web.Mount(mux, "/api/ucp/", ucp.New(s, address, pages, "1.2.3", web.NewMetrics()).Routes())
	return mux
}

// send returns the status and the body of an answer.
func (a agent) send(method, path, body string, header ...string) (int, string) {
	a.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i < len(header); i += 2 {
		r.Header.Add(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	a.door.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// routes are the operations over HTTP.
var routes = map[string]string{
	"search_catalog": "POST /catalog/search", "lookup_catalog": "POST /catalog/lookup", "get_product": "POST /catalog/product",
	"create_checkout": "POST /checkout-sessions", "get_checkout": "GET /checkout-sessions/ID", "update_checkout": "PUT /checkout-sessions/ID",
	"complete_checkout": "POST /checkout-sessions/ID/complete", "cancel_checkout": "POST /checkout-sessions/ID/cancel",
}

// call is what an agent does. A call without a profile names the guest.
type call struct{ do, id, body, key, profile string }

// answer is what the tests read of the answers of both doors.
type answer struct {
	raw    string
	status int
	UCP    struct{ Status string }
	ID     string
	Status string
	Lines  []struct {
		Item     struct{ ID string }
		Quantity int
	} `json:"line_items"`
	Totals []struct {
		Type   string
		Amount int
	}
	Messages []struct{ Type, Code, Severity, Path, Content string }
	Continue string `json:"continue_url"`
	Expires  string `json:"expires_at"`
	Order    struct {
		ID   string
		Link string `json:"permalink_url"`
	}
	Products   []product
	Product    product
	Pagination struct {
		More   bool `json:"has_next_page"`
		Cursor string
		Total  int `json:"total_count"`
	}
	Code   string // of a refusal
	Number int    // of a refusal over MCP
}

type product struct {
	ID, URL  string
	Variants []struct {
		ID           string
		Availability struct {
			Available bool
			Status    string
		}
		Inputs []struct{ ID, Match string }
	}
}

// codes are the codes of all messages, in one line.
func (a answer) codes() string {
	var all []string
	for _, m := range a.Messages {
		all = append(all, m.Code)
	}
	return strings.Join(all, " ")
}

// call makes a call. Each checkout has to end with the warning that this shop is
// a demo, so call takes it off, and the tests see the other messages.
func (a agent) call(c call) answer {
	a.t.Helper()
	out := a.ask(c)
	if out.Status == "" {
		return out
	}
	last := len(out.Messages) - 1
	if last < 0 || out.Messages[last].Type != "warning" || out.Messages[last].Code != "demo_shop" {
		a.t.Fatalf("this does not say that nothing is charged: %s", out.raw)
	}
	out.Messages = out.Messages[:last]
	return out
}

func (a agent) ask(c call) answer {
	a.t.Helper()
	if c.profile == "" {
		c.profile = guest
	}
	var out answer
	if a.mcp == "" {
		method, path, _ := strings.Cut(routes[c.do], " ")
		header := []string{"UCP-Agent", `name="test", profile="` + c.profile + `"`}
		if c.key != "" {
			header = append(header, "Idempotency-Key", c.key)
		}
		out.status, out.raw = a.send(method, "/api/ucp"+strings.Replace(path, "ID", c.id, 1), c.body, header...)
		a.decode(out.raw, &out)
		return out
	}
	part := "checkout"
	if strings.HasSuffix(c.do, "_catalog") || c.do == "get_product" {
		part = "catalog"
	}
	arguments := map[string]any{"meta": map[string]any{"ucp-agent": map[string]string{"profile": c.profile}, "idempotency-key": c.key}, "id": c.id}
	if c.body != "" {
		arguments[part] = jsontext.Value(c.body)
	}
	params := map[string]any{"name": c.do, "arguments": arguments}
	if a.mcp == newest {
		params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": newest, "io.modelcontextprotocol/clientCapabilities": struct{}{}}
	}
	data, err := json.Marshal(params)
	must(a.t, err)
	status, body := a.send("POST", "/api/ucp/mcp", `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(data)+`}`,
		"MCP-Protocol-Version", a.mcp, "Mcp-Method", "tools/call", "Mcp-Name", c.do)
	var reply struct {
		ID     int
		Result struct {
			Structured jsontext.Value `json:"structuredContent"`
			Content    []struct{ Type, Text string }
		}
		Error struct {
			Code    int
			Message string
			Data    jsontext.Value
		}
	}
	a.decode(body, &reply)
	if reply.ID != 7 {
		a.t.Errorf("the answer has the id %d", reply.ID)
	}
	out.status, out.Number, out.raw = status, reply.Error.Code, string(reply.Result.Structured)
	if out.Number != 0 {
		out.raw = string(reply.Error.Data)
	} else if reply.Result.Content[0].Text != out.raw {
		a.t.Errorf("the text and the structured content differ:\n%s\n%s", reply.Result.Content[0].Text, out.raw)
	}
	a.decode(out.raw, &out)
	return out
}

func (a agent) decode(data string, v any) {
	a.t.Helper()
	if err := json.Unmarshal([]byte(data), v, json.MatchCaseInsensitiveNames(true)); err != nil {
		a.t.Fatalf("%v in %s", err, data)
	}
}

// The revisions of MCP that the tests use.
const newest, older = "2026-07-28", "2025-11-25"

// everywhere runs a test over HTTP and over MCP.
func everywhere(t *testing.T, test func(t *testing.T, s *shop.Shop, a agent)) {
	for _, revision := range []string{"", newest, older} {
		t.Run(cmp.Or(revision, "HTTP"), func(t *testing.T) {
			s := sample.New()
			a := newAgent(t, s)
			a.mcp = revision
			test(t, s, a)
		})
	}
}

func TestAnAgentPicksAndAPersonOrders(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		found := a.call(call{do: "search_catalog", body: `{"query":"brush","pagination":{"limit":1}}`})
		if len(found.Products) != 1 || !found.Pagination.More || found.Pagination.Total < 2 {
			t.Fatalf("got %s", found.raw)
		}
		id := found.Products[0].ID
		if next := a.call(call{do: "search_catalog", body: `{"query":"brush","pagination":{"limit":1,"cursor":"` + found.Pagination.Cursor + `"}}`}); next.Products[0].ID == id {
			t.Error("the second page is the same as the first")
		}

		made := a.call(call{do: "create_checkout", body: `{"line_items":[{"item":{"id":"` + id + `"},"quantity":2}]}`})
		if made.Status != "requires_escalation" || made.codes() != "buyer_confirmation_required" || made.Continue != address+"/api/checkout/"+made.ID || made.Expires == "" {
			t.Fatalf("got %s", made.raw)
		}
		if created := made.status == http.StatusCreated; created != (a.mcp == "") {
			t.Errorf("the status is %d", made.status)
		}
		more := a.call(call{do: "update_checkout", id: made.ID, body: `{"line_items":[{"item":{"id":"` + id + `"},"quantity":3}]}`})
		if more.status != http.StatusOK || more.ID != made.ID || more.Lines[0].Quantity != 3 || more.Totals[2].Amount != more.Totals[0].Amount+499 {
			t.Fatalf("got %d %s", more.status, more.raw)
		}

		person := shop.NewCartID()
		who, err := s.Customers.SignIn(t.Context(), sample.Guest)
		must(t, err)
		b, err := s.AgentCart(t.Context(), made.ID)
		must(t, err)
		must(t, s.TakeOver(t.Context(), made.ID, b.Version, person))
		late := a.call(call{do: "update_checkout", id: made.ID, body: `{"line_items":[{"item":{"id":"` + id + `"},"quantity":9}]}`})
		if late.Status != "requires_escalation" || late.codes() != "buyer_confirmation_required checkout_taken_over" || late.Lines[0].Quantity != 3 {
			t.Errorf("got %s", late.raw)
		}

		o, err := s.PlaceOrder(t.Context(), who.ID, person)
		must(t, err)
		done := a.call(call{do: "get_checkout", id: made.ID})
		if done.Status != "completed" || done.Order.ID != o.ID || done.Order.Link != address+"/orders.html?id="+o.ID || done.Continue != "" || done.Expires != "" || len(done.Messages) != 0 {
			t.Errorf("got %s", done.raw)
		}
		if paid := a.call(call{do: "complete_checkout", id: made.ID, key: "k"}); paid.Status != "completed" || len(paid.Messages) != 0 {
			t.Errorf("got %s", paid.raw)
		}
		if end := a.call(call{do: "cancel_checkout", id: made.ID, key: "k"}); end.Status != "completed" || end.codes() != "already_completed" {
			t.Errorf("got %s", end.raw)
		}
	})
}

func TestTheCatalog(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		all := a.call(call{do: "search_catalog", body: `{"query":"cat","pagination":{"limit":1000}}`})
		if all.Pagination.More || all.Pagination.Cursor != "" || len(all.Products) != all.Pagination.Total {
			t.Errorf("got %d products and %+v", len(all.Products), all.Pagination)
		}
		if ten := a.call(call{do: "search_catalog", body: `{"filters":{"price":{"min":1}}}`}); len(ten.Products) != 10 {
			t.Errorf("a page has %d products", len(ten.Products))
		}
		if euro := a.call(call{do: "search_catalog", body: `{"query":"brush","context":{"currency":"EUR"}}`}); len(euro.Products) == 0 {
			t.Errorf("somebody who pays in euros finds nothing: %s", euro.raw)
		}
		nothing := a.call(call{do: "search_catalog", body: `{"query":"litter box","filters":{"price":{"max":20}}}`})
		if len(nothing.Products) != 0 || nothing.codes() != "nothing_found" || !strings.Contains(nothing.raw, "in US cents") || !strings.Contains(nothing.raw, ": Auto Feeders, Bowls, Brushes, ") {
			t.Errorf("a search that finds nothing helps nobody: %s", nothing.raw)
		}
		one := a.call(call{do: "get_product", body: `{"id":"MU-141"}`}).Product
		if stock := one.Variants[0].Availability; !stock.Available || stock.Status != "in_stock" || one.URL != address+"/product.html?id=MU-141" {
			t.Errorf("got %+v", one)
		}
		for id, colors := range map[string]bool{"MU-142": true, "MU-111": false} {
			if got := a.call(call{do: "get_product", body: `{"id":"` + id + `"}`}).raw; strings.Contains(got, "The color cannot be chosen") != colors {
				t.Errorf("%s has colors, %t: got %s", id, colors, got)
			}
		}
		if gone := a.call(call{do: "get_product", body: `{"id":"` + soldOut + `"}`}).Product.Variants[0].Availability; gone.Available || gone.Status != "out_of_stock" {
			t.Errorf("sold out: got %+v", gone)
		}
		if none := a.call(call{do: "get_product", body: `{"id":"MU-000"}`}); none.status != http.StatusOK || none.UCP.Status != "error" || none.codes() != "not_found" || none.Continue != address+"/" {
			t.Errorf("no such product: got %d %s", none.status, none.raw)
		}
		some := a.call(call{do: "lookup_catalog", body: `{"ids":["MU-111","MU-000","MU-111"]}`})
		if len(some.Products) != 1 || some.Products[0].Variants[0].Inputs[0].ID != "MU-111" || some.codes() != "not_found" || some.Messages[0].Content != "MU-000" {
			t.Errorf("got %s", some.raw)
		}
	})
}

func TestAnAgentCannotOrder(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		made := a.call(call{do: "create_checkout", body: oneBowl})
		before, err := s.AgentCart(t.Context(), made.ID)
		must(t, err)
		paid := a.call(call{do: "complete_checkout", id: made.ID, key: "k", body: `{"payment":{"instruments":[{"type":"card","number":"4111111111111111"}]}}`})
		if paid.status != http.StatusOK || paid.Status != "requires_escalation" || paid.codes() != "buyer_confirmation_required agent_cannot_order" || strings.Contains(paid.raw, "4111") {
			t.Errorf("got %d %s", paid.status, paid.raw)
		}
		after, err := s.AgentCart(t.Context(), made.ID)
		must(t, err)
		if after.State != shop.Open || after.Version != before.Version {
			t.Errorf("the cart has changed: %+v", after.Cart)
		}
	})
}

func TestWhatCannotBeOrdered(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		for _, test := range []struct{ name, lines, status, codes string }{
			{"sold out", `{"item":{"id":"` + soldOut + `"},"quantity":1}`, "incomplete", "out_of_stock"},
			{"too many", `{"item":{"id":"MU-111"},"quantity":1},{"item":{"id":"` + few + `"},"quantity":3}`, "incomplete", "out_of_stock"},
			{"one unknown", `{"item":{"id":"MU-111"},"quantity":1},{"item":{"id":"nothing"},"quantity":3}`, "requires_escalation", "buyer_confirmation_required item_unavailable"},
			{"all unknown", `{"item":{"id":"nothing"},"quantity":3}`, "", "item_unavailable"},
			{"no lines", ``, "", "nothing_to_order"},
			{"by the kilo", `{"item":{"id":"MU-111","quantity_unit":{"unit":"KGM","scale":0}},"quantity":1}`, "", "quantity_unit_unavailable"},
			{"by tenths of a piece", `{"item":{"id":"MU-111","quantity_unit":{"unit":"C62","scale":1}},"quantity":10}`, "", "quantity_unit_unavailable"},
			{"by the piece", `{"item":{"id":"MU-111","quantity_unit":{"unit":"C62","scale":0}},"quantity":1}`, "requires_escalation", "buyer_confirmation_required"},
		} {
			got := a.call(call{do: "create_checkout", body: `{"line_items":[` + test.lines + `]}`})
			if got.Status != test.status || got.codes() != test.codes || (got.UCP.Status == "error") != (test.status == "") {
				t.Errorf("%s: got %s", test.name, got.raw)
			}
		}
		got := a.call(call{do: "create_checkout", body: `{"line_items":[{"item":{"id":"MU-111"},"quantity":1},{"item":{"id":"` + few + `"},"quantity":3}]}`})
		if got.Messages[0].Path != "$.line_items[1]" || !strings.Contains(got.Messages[0].Content, "only 2") {
			t.Errorf("the message does not say which line and how many: %s", got.raw)
		}
		if got.Continue == "" || got.Expires == "" { // the person can take what there is
			t.Errorf("there is no link: %s", got.raw)
		}
	})
}

func TestACanceledCheckoutStaysCanceled(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		made := a.call(call{do: "create_checkout", body: oneBowl})
		if got := a.call(call{do: "cancel_checkout", id: made.ID, key: "1"}); got.Status != "canceled" || got.Continue != "" || len(got.Messages) != 0 {
			t.Errorf("got %s", got.raw)
		}
		for _, again := range []call{{do: "cancel_checkout", key: "2"}, {do: "complete_checkout", key: "3", body: `{}`}, {do: "update_checkout", body: `{"line_items":[{"item":{"id":"MU-111"},"quantity":2}]}`}} {
			again.id = made.ID
			if got := a.call(again); got.status != http.StatusOK || got.Status != "canceled" || got.codes() != "already_canceled" {
				t.Errorf("%s: got %d %s", again.do, got.status, got.raw)
			}
		}
	})
}

func TestCallsAreChecked(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		made := a.call(call{do: "create_checkout", body: oneBowl}).ID
		search, line := `{"query":"feeder"}`, `{"line_items":[{"item":{"id":"MU-111"},"quantity":%d}]}`
		for _, test := range []struct {
			name   string
			call   call
			status int
			code   string
			number int
		}{
			{"no profile", call{do: "search_catalog", body: search, profile: "none"}, 400, "invalid_profile_url", -32001},
			{"a profile that is not here", call{do: "search_catalog", body: search, profile: "https://agent.example.com/profile.json"}, 403, "profile_not_trusted", -32000},
			{"a profile without a host", call{do: "search_catalog", body: search, profile: "https:///api/ucp/guest-profile.json"}, 400, "invalid_profile_url", -32001},
			{"nothing to look for", call{do: "search_catalog", body: `{}`}, 400, "invalid_request", -32602},
			{"no body", call{do: "lookup_catalog"}, 400, "invalid_request", -32602},
			{"a number for a word", call{do: "search_catalog", body: `{"query":1}`}, 400, "invalid_request", -32602},
			{"less than nothing", call{do: "search_catalog", body: `{"query":"a","pagination":{"limit":-1}}`}, 400, "invalid_request", -32602},
			{"no ids", call{do: "lookup_catalog", body: `{"ids":[]}`}, 400, "invalid_request", -32602},
			{"no id", call{do: "get_product", body: `{}`}, 400, "invalid_request", -32602},
			{"too many ids", call{do: "lookup_catalog", body: `{"ids":["` + strings.Repeat(`a","`, 50) + `a"]}`}, 400, "request_too_large", -32602},
			{"no pieces", call{do: "create_checkout", body: fmt.Sprintf(line, 0)}, 400, "invalid_request", -32602},
			{"too many pieces", call{do: "update_checkout", id: made, body: fmt.Sprintf(line, 100)}, 400, "invalid_request", -32602},
			{"a product with a very long id", call{do: "create_checkout", body: strings.Replace(fmt.Sprintf(line, 1), "MU-111", strings.Repeat("M", 65), 1)}, 400, "invalid_request", -32602},
			{"a new line without a product", call{do: "create_checkout", body: `{"line_items":[{"id":"MU-111","quantity":1}]}`}, 400, "invalid_request", -32602},
			{"a changed line without a product", call{do: "update_checkout", id: made, body: `{"line_items":[{"id":"MU-111","quantity":1}]}`}, 400, "invalid_request", -32602},
			{"a very long key", call{do: "create_checkout", key: strings.Repeat("k", 256), body: fmt.Sprintf(line, 1)}, 400, "invalid_request", -32602},
			{"a very long id", call{do: "cancel_checkout", id: strings.Repeat("a", 256), key: "k"}, 400, "invalid_request", -32602},
			{"a key that is easy to guess", call{do: "create_checkout", key: "1", body: fmt.Sprintf(line, 1)}, 400, "invalid_request", -32602},
			{"the key from the documents", call{do: "create_checkout", key: "550e8400-e29b-41d4-a716-446655440000", body: fmt.Sprintf(line, 1)}, 400, "invalid_request", -32602},
			{"a key from many examples", call{do: "create_checkout", key: "123E4567-E89B-12D3-A456-426614174000", body: fmt.Sprintf(line, 1)}, 400, "invalid_request", -32602},
		} {
			got := a.call(test.call)
			switch a.mcp {
			case "":
				test.number = 0
			case older:
				test.status = http.StatusOK
			}
			if got.status != test.status || got.Code != test.code || got.Number != test.number {
				t.Errorf("%s: got %d %q %d (%s)", test.name, got.status, got.Code, got.Number, got.raw)
			}
		}
		for _, do := range []string{"get_checkout", "update_checkout", "complete_checkout", "cancel_checkout"} {
			if got := a.call(call{do: do, id: "a_nothing", key: "k", body: fmt.Sprintf(line, 1)}); got.status != http.StatusOK || got.UCP.Status != "error" || got.codes() != "not_found" {
				t.Errorf("%s of a checkout that does not exist: got %d %s", do, got.status, got.raw)
			}
		}
	})
}

// A model corrects its call by the text of the refusal.
func TestARefusalSaysWhatToSend(t *testing.T) {
	everywhere(t, func(t *testing.T, _ *shop.Shop, a agent) {
		profile := "the header UCP-Agent: profile="
		if a.mcp != "" {
			profile = `in the arguments: \"meta\": {\"ucp-agent\"`
		}
		for _, test := range []struct {
			call call
			want string
		}{
			{call{do: "search_catalog", body: `{"query":1}`}, "/query must be a text."},
			{call{do: "search_catalog", body: `{"query":"brush","context":{"currency":"EUR"},"filters":{"price":{"max":1000}}}`}, "in US cents"},
			{call{do: "lookup_catalog", body: `{"ids":"MU-111"}`}, "/ids must be a list."},
			{call{do: "create_checkout", body: `{"line_items":[{"item":"MU-111","quantity":1}]}`}, "/line_items/0/item must be an object."},
			{call{do: "lookup_catalog", body: `{"id":"MU-111"}`}, "as a list in ids"},
			{call{do: "get_product", body: `{"product_id":"MU-111"}`}, "as id"},
			{call{do: "create_checkout", body: `{"items":[{"id":"MU-111"}]}`}, "in line_items"},
			{call{do: "create_checkout", body: `{"line_items":[{"item":{"id":"MU-111"}}]}`}, "quantity"},
			{call{do: "create_checkout", body: `{"line_items":[{"item":{"id":"MU-111"},"quantity":"1"}]}`}, "/line_items/0/quantity must be a whole number."},
			{call{do: "search_catalog", body: `{"query":"brush"}`, profile: "none"}, profile},
			{call{do: "search_catalog", body: `{"query":"brush","filters":{"max_price":1000}}`}, "only these filters"},
			{call{do: "search_catalog", body: `{"query":"brush","filters":{"price":{"lte":1000}}}`}, "only these filters"},
		} {
			if got := a.call(test.call); !strings.Contains(got.raw, test.want) {
				t.Errorf("%s: got %s", test.call.body, got.raw)
			}
		}
	})
}

func TestARepeatedCallIsDoneOnce(t *testing.T) {
	everywhere(t, func(t *testing.T, s *shop.Shop, a agent) {
		create := call{do: "create_checkout", key: goodKey, body: oneBowl}
		first := a.call(create)
		if again := a.call(create); again.raw != first.raw || again.status != first.status {
			t.Errorf("got %d %s\nafter %d %s", again.status, again.raw, first.status, first.raw)
		}
		create.body = `{"line_items":[{"item":{"id":"MU-111"},"quantity":2}]}`
		if other := a.call(create); other.Code != "idempotency_conflict" || a.mcp != older && other.status != http.StatusConflict {
			t.Errorf("another call with the same key: got %d %s", other.status, other.raw)
		}
		update := call{do: "update_checkout", id: first.ID, key: goodKey, body: create.body}
		if got := a.call(update); got.Lines[0].Quantity != 2 {
			t.Errorf("the same key for another operation: got %s", got.raw)
		}
		update.id = a.call(call{do: "create_checkout", body: oneBowl}).ID
		if got := a.call(update); got.ID != update.id {
			t.Errorf("the same key for another checkout: got %s", got.raw)
		}
		if got := a.call(call{do: "cancel_checkout", id: update.id, key: goodKey}); got.Status != "canceled" {
			t.Errorf("the same key to cancel: got %s", got.raw)
		}
	})
}

// spy is a shop that needs a second for each cart and counts them.
type spy struct {
	ucp.Shop
	mu    sync.Mutex
	calls int
	err   error // the first call fails with it
	query shop.Query
}

func (s *spy) FillAgentCart(ctx context.Context, id string, lines []shop.Line) (shop.PricedCart, error) {
	time.Sleep(time.Second)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if err := ctx.Err(); err != nil {
		return shop.PricedCart{}, err
	}
	if s.calls == 1 && s.err != nil {
		return shop.PricedCart{}, s.err
	}
	return s.Shop.FillAgentCart(ctx, id, lines)
}

func (s *spy) Search(ctx context.Context, q shop.Query) (shop.Page, error) {
	s.query = q
	return s.Shop.Search(ctx, q)
}

const (
	oneBowl = `{"line_items":[{"item":{"id":"MU-111"},"quantity":1}]}`
	goodKey = "7c9d2f0e-1111-4222-8333-944455566677"
)

func TestACallCanBeRepeatedAfterAFailure(t *testing.T) {
	create := call{do: "create_checkout", key: goodKey, body: oneBowl}
	for _, test := range []struct {
		err    error
		status int
		code   string
	}{
		{&shop.Problem{Kind: shop.Unavailable, Message: "The cart does not answer.", Cause: errors.New("10.0.0.7: no route")}, 503, "unavailable"},
		{errors.New("10.0.0.7: broken"), 500, "internal_error"},
	} {
		synctest.Test(t, func(t *testing.T) {
			a := newAgent(t, &spy{Shop: sample.New(), err: test.err})
			got := a.call(create)
			if got.status != test.status || got.Code != test.code || strings.Contains(got.raw, "10.0.0.7") {
				t.Errorf("got %d %s", got.status, got.raw)
			}
			if got := a.call(create); got.status != http.StatusCreated {
				t.Errorf("the second try: got %d %s", got.status, got.raw)
			}
		})
	}
}

func TestTheSameCallTwiceAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &spy{Shop: sample.New()}
		a := newAgent(t, s)
		var wg sync.WaitGroup
		var got [8]answer
		for i := range got {
			wg.Go(func() { got[i] = a.call(call{do: "create_checkout", key: goodKey, body: oneBowl}) })
		}
		wg.Wait()
		for _, one := range got {
			if one.raw != got[0].raw || one.status != http.StatusCreated {
				t.Errorf("got %d %s", one.status, one.raw)
			}
		}
		if s.calls != 1 {
			t.Errorf("the shop was called %d times", s.calls)
		}
	})
}

func TestAnAgentThatHangsUpFindsItsAnswerLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &spy{Shop: sample.New()}
		a := newAgent(t, s)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second/2)
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, "POST", "/api/ucp/checkout-sessions", strings.NewReader(oneBowl))
		r.Header.Set("UCP-Agent", `profile="`+guest+`"`)
		r.Header.Set("Idempotency-Key", goodKey)
		a.door.ServeHTTP(httptest.NewRecorder(), r)
		if got := a.call(call{do: "create_checkout", key: goodKey, body: oneBowl}); got.status != http.StatusCreated || s.calls != 1 {
			t.Errorf("got %d after %d calls of the shop", got.status, s.calls)
		}
	})
}

func TestTooManyChanges(t *testing.T) {
	a := newAgent(t, sample.New())
	for range 200 {
		r := httptest.NewRequest("POST", "/api/ucp/checkout-sessions", strings.NewReader(oneBowl))
		r.Header.Set("UCP-Agent", `profile="`+guest+`"`)
		w := httptest.NewRecorder()
		a.door.ServeHTTP(w, r)
		if w.Code != http.StatusTooManyRequests {
			continue
		}
		if body := w.Body.String(); w.Header().Get("Retry-After") != "5" || !strings.Contains(body, `"code":"rate_limited"`) || !strings.Contains(body, `"retry_after":5`) {
			t.Errorf("got %v %s", w.Header(), body)
		}
		if look := a.call(call{do: "search_catalog", body: `{"query":"feeder"}`}); look.status != http.StatusOK {
			t.Errorf("looking around is refused too: %d", look.status)
		}
		return
	}
	t.Error("200 new checkouts at once were all taken")
}

func TestAnAnswerHasAtMost50Products(t *testing.T) {
	s := &spy{Shop: sample.New()}
	newAgent(t, s).call(call{do: "search_catalog", body: `{"query":"feeder","pagination":{"limit":1000}}`})
	if s.query.Limit != 50 {
		t.Errorf("the catalogue was asked for %d products", s.query.Limit)
	}
}

func TestAnotherWordInTheHeaderIsNoProfile(t *testing.T) {
	a := newAgent(t, sample.New())
	if status, body := a.send("POST", "/api/ucp/catalog/search", `{"query":"feeder"}`, "UCP-Agent", `other-profile="`+guest+`"`); status != http.StatusBadRequest {
		t.Errorf("without a profile: got %d %s", status, body)
	}
}

func TestACallThatIsTooLarge(t *testing.T) {
	a := newAgent(t, sample.New())
	a.door = http.MaxBytesHandler(a.door, 10)
	if got := a.call(call{do: "search_catalog", body: `{"query":"feeder"}`}); got.status != http.StatusRequestEntityTooLarge || got.Code != "request_too_large" {
		t.Errorf("a large call: got %d %s", got.status, got.raw)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
