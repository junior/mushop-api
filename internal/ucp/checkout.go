package ucp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/junior/mushop-api/internal/shop"
)

// checkout is the cart of an agent in the form of UCP. Its id is the cart's.
type checkout struct {
	UCP      header    `json:"ucp"`
	ID       string    `json:"id"`
	Status   string    `json:"status"`
	Lines    []line    `json:"line_items"`
	Currency string    `json:"currency"`
	Totals   []total   `json:"totals"`
	Links    []string  `json:"links"` // UCP demands it, but this shop has no terms to show
	Messages []message `json:"messages,omitempty"`
	Continue string    `json:"continue_url,omitzero"` // the link for the person
	Expires  time.Time `json:"expires_at,omitzero"`
	Order    *order    `json:"order,omitzero"`
}

// The states of a checkout that this shop uses.
const (
	incomplete         = "incomplete"          // the agent has to change something
	requiresEscalation = "requires_escalation" // a person has to go on
	completed          = "completed"
	canceled           = "canceled"
)

type line struct {
	ID       string  `json:"id"`
	Item     item    `json:"item"`
	Quantity int     `json:"quantity"`
	Totals   []total `json:"totals"`
}

type item struct {
	ID    string     `json:"id"`
	Title string     `json:"title"`
	Price shop.Cents `json:"price"`
}

type total struct {
	Type   string     `json:"type"`
	Amount shop.Cents `json:"amount"`
	Text   string     `json:"display_text,omitzero"`
}

type order struct {
	ID   string `json:"id"`
	Link string `json:"permalink_url"`
}

// header says which release an answer follows and which part of UCP it is from.
type header struct {
	Version      string                  `json:"version"`
	Status       string                  `json:"status,omitzero"`
	Capabilities map[string][]capability `json:"capabilities,omitempty"`
	Payment      *struct{}               `json:"payment_handlers,omitzero"` // UCP demands it in a checkout, and it is empty: agents cannot pay
}

type capability struct {
	Version string `json:"version"`
}

func used(name string) header {
	return header{Version: release, Capabilities: map[string][]capability{"dev.ucp.shopping." + name: {{release}}}}
}

// message says what the agent, or the person, can do about something. An agent
// has to show a warning to the person.
type message struct {
	Type     string `json:"type"` // error, warning or info
	Code     string `json:"code"`
	Severity string `json:"severity,omitzero"` // only an error has one: who can do something about it
	Path     string `json:"path,omitzero"`     // the part of the answer that it is about
	Text     string `json:"content"`
}

const (
	agentCan  = "recoverable"
	personCan = "requires_buyer_review"
	nobodyCan = "unrecoverable"
)

// Everybody who sees prices should know this, and not every agent passes
// the instructions of an MCP server on to its model.
var demo = message{Type: "warning", Code: "demo_shop", Text: "This is a demo shop. Nothing is charged and nothing is shipped."}

// nothing is why an answer has no product and no checkout in it. For UCP that is
// not an error of the call.
type nothing struct{ code, text string }

func (n nothing) Error() string { return n.text }

var noCheckout = nothing{"not_found", "There is no checkout with this id. Each one ends a day after its last change. Create a new one."}

// envelope is what an agent gets instead.
type envelope struct {
	UCP      header    `json:"ucp"`
	Messages []message `json:"messages"`
	Continue string    `json:"continue_url,omitzero"`
}

func (c call) envelope(n nothing) envelope {
	out := envelope{UCP: header{Version: release, Status: "error"}, Messages: []message{{Type: "error", Code: n.code, Severity: nobodyCan, Text: n.text}}}
	if c.known {
		out.Continue = c.shop + "/"
	}
	return out
}

// show turns the cart of an agent into a checkout. More messages can be added.
func (c call) show(b shop.PricedCart, more ...message) checkout {
	out := checkout{
		UCP: used("checkout"), ID: b.ID, Currency: shop.Currency,
		Totals: []total{{"subtotal", b.Sums.Subtotal, ""}, {"fulfillment", b.Sums.Shipping, "Shipping"}, {"total", b.Sums.Total, ""}},
	}
	out.UCP.Payment = &struct{}{}
	for _, i := range b.Items {
		out.Lines = append(out.Lines, line{
			ID: i.Product.ID, Item: item{i.Product.ID, i.Product.Title, i.Product.Price}, Quantity: i.Quantity,
			Totals: []total{{"subtotal", i.Total, ""}, {"total", i.Total, ""}},
		})
	}
	switch b.State {
	case shop.Ordered:
		out.Status, out.Order = completed, &order{b.Order, c.shop + "/orders.html?id=" + url.QueryEscape(b.Order)}
	case shop.Canceled:
		out.Status = canceled
	case shop.Taken:
		out.Status = requiresEscalation
		out.Messages = []message{{
			Type: "error", Code: "buyer_confirmation_required", Severity: personCan,
			Text: "The person has put these things into their own cart, but has not ordered them.",
		}}
	default:
		out.Status, out.Messages = open(b)
	}
	if out.Status == incomplete || out.Status == requiresEscalation {
		out.Continue, out.Expires = c.shop+"/api/checkout/"+b.ID, b.Until
	}
	out.Messages = append(append(out.Messages, more...), demo)
	return out
}

// open says what has to happen next with a cart that nobody has taken yet.
func open(b shop.PricedCart) (status string, messages []message) {
	for n, i := range b.Items {
		if i.Product.Stock >= i.Quantity {
			continue
		}
		text := i.Product.Title + " is sold out. Update the checkout without it."
		if i.Product.Stock > 0 {
			text = fmt.Sprintf("There are only %d of %s in stock. Update the checkout with fewer.", i.Product.Stock, i.Product.Title)
		}
		messages = append(messages, message{Type: "error", Code: "out_of_stock", Severity: agentCan, Path: fmt.Sprintf("$.line_items[%d]", n), Text: text})
	}
	if len(messages) > 0 {
		return incomplete, messages
	}
	return requiresEscalation, []message{{
		Type: "error", Code: "buyer_confirmation_required", Severity: personCan,
		Text: "The list is ready, and a person has to order it. Give them the link in continue_url. There they put the list into their own cart, sign in and order.",
	}}
}

// closed says why a checkout can no longer be changed.
func closed(b shop.PricedCart) message {
	switch b.State {
	case shop.Taken:
		return message{
			Type: "error", Code: "checkout_taken_over", Severity: personCan,
			Text: "The person has put these things into their own cart, so nothing was changed. Create a new checkout for other things.",
		}
	case shop.Ordered:
		return message{
			Type: "error", Code: "already_completed", Severity: nobodyCan,
			Text: "The person has ordered this, so nothing was changed. Create a new checkout for other things.",
		}
	}
	return message{
		Type: "error", Code: "already_canceled", Severity: nobodyCan,
		Text: "This checkout has ended, so nothing was changed. Ask the person before you create a new one.",
	}
}

// cart returns the cart behind a checkout.
func (d *Door) cart(ctx context.Context, c call) (shop.PricedCart, error) {
	b, err := d.shop.AgentCart(ctx, c.id)
	if shop.KindOf(err) == shop.NotFound {
		err = noCheckout
	}
	return b, err
}

func (d *Door) get(ctx context.Context, c call) (any, error) {
	b, err := d.cart(ctx, c)
	if err != nil {
		return nil, err
	}
	return c.show(b), nil
}

// fill makes a checkout, or replaces the lines of one that exists.
func (d *Door) fill(ctx context.Context, c call) (any, error) {
	var ask struct {
		Lines []struct {
			Item struct {
				ID   string `json:"id"`
				Unit *struct {
					Unit  string `json:"unit"`
					Scale int    `json:"scale"`
				} `json:"quantity_unit"`
			} `json:"item"`
			Quantity int `json:"quantity"`
		} `json:"line_items"`
	}
	if err := read(c.body, &ask); err != nil {
		return nil, err
	}
	if len(ask.Lines) == 0 {
		return nil, nothing{"nothing_to_order", "Send at least one line in line_items. Search the catalog for products."}
	}
	var lines []shop.Line
	for n, l := range ask.Lines {
		if u := l.Item.Unit; u != nil && (u.Unit != "C62" || u.Scale != 0) { // C62 means pieces
			return nil, nothing{"quantity_unit_unavailable", "This shop sells everything by the piece. Send the lines again without quantity_unit."}
		}
		if len(l.Item.ID) == 0 || len(l.Item.ID) > 64 {
			return nil, invalid(fmt.Sprintf(`The line at /line_items/%d has no id of a product. A line looks like this: {"item": {"id": "MU-141"}, "quantity": 1}`, n))
		}
		lines = append(lines, shop.Line{Product: l.Item.ID, Quantity: l.Quantity})
	}
	b, err := d.shop.FillAgentCart(ctx, c.id, lines)
	if p, ok := errors.AsType[*shop.Problem](err); ok {
		switch {
		case p.Kind == shop.CartClosed:
			if b, err = d.cart(ctx, c); err != nil {
				return nil, err
			}
			return c.show(b, closed(b)), nil
		case p.Kind == shop.NotFound && p.Product != "":
			return nil, nothing{"item_unavailable", p.Message}
		case p.Kind == shop.NotFound:
			return nil, noCheckout
		}
	}
	if err != nil {
		return nil, err
	}
	var missing []message
	for _, l := range lines {
		if !slices.ContainsFunc(b.Lines, func(have shop.Line) bool { return have.Product == l.Product }) {
			missing = append(missing, message{Type: "warning", Code: "item_unavailable", Text: fmt.Sprintf("There is no product with the id %q, so it was left out.", l.Product)})
		}
	}
	return c.show(b, missing...), nil
}

// complete would place the order in another shop. Here only a person can do
// that, so it changes nothing. What came with it for a payment is not read.
func (d *Door) complete(ctx context.Context, c call) (any, error) {
	b, err := d.cart(ctx, c)
	if err != nil {
		return nil, err
	}
	switch b.State {
	case shop.Ordered:
		return c.show(b), nil
	case shop.Canceled:
		return c.show(b, closed(b)), nil
	}
	return c.show(b, message{
		Type: "error", Code: "agent_cannot_order", Severity: personCan,
		Text: "Only a person can order in this shop. Nothing was ordered, and no payment was taken.",
	}), nil
}

func (d *Door) cancel(ctx context.Context, c call) (any, error) {
	b, err := d.cart(ctx, c)
	if err != nil {
		return nil, err
	}
	if b.State == shop.Ordered || b.State == shop.Canceled {
		return c.show(b, closed(b)), nil
	}
	if b, err = d.shop.CancelAgentCart(ctx, c.id); err != nil {
		return nil, err
	}
	return c.show(b), nil
}
