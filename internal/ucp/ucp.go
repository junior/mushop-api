// Package ucp lets AI agents shop here. It follows the Universal Commerce
// Protocol (UCP), over plain HTTP and over the Model Context Protocol (MCP).
//
// An agent can look for products and put a purchase together. It cannot order.
// It gets a link for a person, who orders on the pages of the shop.
package ucp

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"

	"github.com/junior/mushop-api/internal/bounded"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// release is the version of UCP.
const release = "2026-08-25"

// Shop is what an agent may do. There is no way in it to order, to sign in or
// to see anything about a customer, so the compiler keeps this rule.
type Shop interface {
	Search(ctx context.Context, q shop.Query) (shop.Page, error)
	Lookup(ctx context.Context, ids []string) ([]shop.Product, error)
	AgentCart(ctx context.Context, id string) (shop.PricedCart, error)
	FillAgentCart(ctx context.Context, id string, lines []shop.Line) (shop.PricedCart, error)
	CancelAgentCart(ctx context.Context, id string) (shop.PricedCart, error)
}

// Door is the way into the shop for agents.
type Door struct {
	shop       Shop
	address    web.Address
	storefront bool // whether the pages of the storefront are there
	version    string
	metrics    *web.Metrics

	changes *web.Budget
	done    *bounded.Map[*change]
}

// New returns the door to a shop. Products have links only if there is a
// storefront. The version is the one of this program.
func New(s Shop, address web.Address, storefront bool, version string, metrics *web.Metrics) *Door {
	return &Door{
		shop: s, address: address, storefront: storefront, version: version, metrics: metrics,
		changes: web.NewBudget(100, time.Second/20),
		done:    bounded.New[*change](1000, 24*time.Hour),
	}
}

// call is what an agent asks for, over HTTP or over MCP.
type call struct {
	protocol string         // http or mcp
	shop     string         // the address of the shop, for links
	known    bool           // whether a person can open that address
	profile  string         // the address where the agent describes itself
	key      string         // the idempotency key: a repeated call has the same one
	id       string         // of the checkout
	body     jsontext.Value // everything else, as the agent has written it
}

// read takes from what an agent sent the part that the shop has a use for. UCP
// has many more fields.
func read(data jsontext.Value, v any) error {
	err := json.Unmarshal(data, v)
	if e, ok := errors.AsType[*json.SemanticError](err); ok && e.GoType != nil {
		return invalid("The value at " + cmp.Or(string(e.JSONPointer), "the top") + " must be " + words(e.GoType) + ".")
	}
	if err != nil {
		return invalid("This call does not say what you want. Over HTTP that is the body, over MCP the argument catalog or checkout.")
	}
	return nil
}

// words says what a field takes, for somebody who does not know Go.
func words(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Struct:
		return "an object"
	case reflect.Slice:
		return "a list"
	case reflect.String:
		return "a text"
	}
	return "a whole number"
}

// answer is what an agent gets.
type answer struct {
	status int // over HTTP
	body   jsontext.Value
}

// run does what an agent asks for. The calls over HTTP and over MCP meet here.
func (d *Door) run(ctx context.Context, op operation, c call) (answer, error) {
	a, err := d.try(ctx, op, c)
	result := "ok"
	if err != nil {
		result = "refused"
	}
	d.metrics.Count("mushop_agent_calls_total", "operation", op.name, "protocol", c.protocol, "result", result)
	slog.InfoContext(ctx, "an agent called", "operation", op.name, "protocol", c.protocol, "result", result)
	return a, err
}

func (d *Door) try(ctx context.Context, op operation, c call) (answer, error) {
	if err := c.checkProfile(); err != nil {
		return answer{}, err
	}
	switch {
	case op.hasID() && c.id == "":
		return answer{}, invalid("Send the id of the checkout as the argument id, next to meta.")
	case op.keyed && c.key == "" && c.protocol == "mcp":
		return answer{}, invalid("Send a new random UUID as meta.idempotency-key.")
	case op.part() == "checkout" && !c.known:
		return answer{}, &refusal{
			status: http.StatusServiceUnavailable, Code: "address_unknown",
			Text: "This shop does not know its own address, so it cannot make a link for a person. Whoever runs it has to set MUSHOP_PUBLIC_URL.",
		}
	case op.reads:
		return d.do(ctx, op, c)
	case !d.changes.Take():
		return answer{}, &refusal{
			status: http.StatusTooManyRequests, Code: "rate_limited", Retry: 5,
			Text: "There are too many calls at the moment. Try again in 5 seconds.",
		}
	}
	return d.once(ctx, op, c)
}

func (d *Door) do(ctx context.Context, op operation, c call) (answer, error) {
	v, err := op.do(d, ctx, c)
	if n, ok := errors.AsType[nothing](err); ok {
		v, err = c.envelope(n), nil
	}
	if err != nil {
		return answer{}, err
	}
	status := http.StatusOK
	if _, made := v.(checkout); made && !op.hasID() {
		status = http.StatusCreated
	}
	body, err := json.Marshal(v)
	return answer{status, body}, err
}

// checkProfile makes sure that the agent has said what it is. UCP wants a shop
// to look up the profile, but this one fetches nothing from addresses that a
// stranger sends. It has a profile that every agent can use.
func (c call) checkProfile() error {
	guest := `Send the one for all agents: the header UCP-Agent: profile="` + c.shop + guestPath + `"`
	if c.protocol == "mcp" {
		guest = `Send the one for all agents, in the arguments: "meta": {"ucp-agent": {"profile": "` + c.shop + guestPath + `"}}`
	}
	u, err := url.Parse(c.profile)
	switch {
	case err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http":
		return &refusal{status: http.StatusBadRequest, Code: "invalid_profile_url", Text: "Every call must name the profile of the agent. " + guest}
	case u.Path != guestPath: // the host can differ, because the shop can have several names
		return &refusal{status: http.StatusForbidden, Code: "profile_not_trusted", Text: "This shop looks up no profiles. " + guest}
	}
	return nil
}

// refusal is why a call was not even tried. UCP demands the same status for it
// over HTTP and over MCP.
type refusal struct {
	status int
	Code   string `json:"code"`
	Text   string `json:"content"`
	Retry  int    `json:"retry_after,omitzero"` // in seconds
}

func (r *refusal) Error() string { return r.Text }

func invalid(text string) *refusal {
	return &refusal{status: http.StatusBadRequest, Code: "invalid_request", Text: text}
}

// refused turns an error into a refusal. If it helps to wait, a header says so.
func refused(w http.ResponseWriter, r *http.Request, err error) *refusal {
	no, ok := errors.AsType[*refusal](err)
	if !ok {
		no = &refusal{status: http.StatusInternalServerError, Code: "internal_error", Text: "Something went wrong in the shop. Try again."}
		p, known := errors.AsType[*shop.Problem](err)
		_, tooLarge := errors.AsType[*http.MaxBytesError](err)
		switch {
		case tooLarge:
			no = &refusal{status: http.StatusRequestEntityTooLarge, Code: "request_too_large", Text: "The call is too large."}
		case known && p.Kind == shop.Invalid:
			no = invalid(p.Message)
		case known && p.Kind == shop.Unavailable:
			no = &refusal{status: http.StatusServiceUnavailable, Code: "unavailable", Text: p.Message, Retry: 5}
		}
		if no.status >= http.StatusInternalServerError {
			slog.WarnContext(r.Context(), "a call by an agent failed", "problem", shop.KindOf(err), "error", cmp.Or(errors.Unwrap(err), err))
		}
	}
	if no.Retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(no.Retry))
	}
	return no
}
