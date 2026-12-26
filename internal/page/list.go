package page

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// view is the page of a list in one of its states: what the person reads, and
// one way on. That is either the offer or a link.
type view struct {
	Alert       string // why the button did not work
	Title, Text string
	Items       []item
	Offer       *offer
	Link, Label string
}

// item is one line of the list.
type item struct {
	shop.Item
	Gone bool // it does not go into the cart
}

// offer is a list that the person can take.
type offer struct {
	Version string          // of the list as the page shows it
	Rest    bool            // something is sold out and stays behind
	Guest   bool            // the sample customer can be used
	Mine    shop.PricedCart // what is in the cart already
	Adds    shop.Cents      // what the list costs on top of that
	Sums    shop.Sums       // of the cart with the list in it
}

// list shows what an agent has picked. It changes nothing.
func (p *Pages) list(w http.ResponseWriter, r *http.Request) error { return p.showList(w, r, nil) }

// take puts what an agent has picked into the cart of the visitor.
func (p *Pages) take(w http.ResponseWriter, r *http.Request) error {
	ctx, before := r.Context(), p.Visitors.Read(r)
	mine, err := p.cart(ctx, before)
	if err != nil {
		return p.showList(w, r, err)
	}
	who, next := before, "/cart.html"
	who.Cart = mine.ID
	if r.PostFormValue("as") == "guest" && p.offersGuest(who) {
		guest, err := p.Shop.Customers.SignIn(ctx, *p.Guest)
		if err != nil {
			return p.showList(w, r, err)
		}
		who, next = who.SignIn(guest.ID), "/checkout.html"
	}
	if err := p.Shop.TakeOver(ctx, r.PathValue("id"), r.PostFormValue("version"), who.Cart); err != nil {
		return p.showList(w, r, err)
	}
	if who != before {
		p.Visitors.Write(w, who)
	}
	if !p.Storefront {
		next = r.URL.Path // there is no page for the cart, but this one says that it worked
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
	return nil
}

// cart returns the cart of the visitor. Somebody who has none gets a new one,
// and so does somebody whose cart was ordered.
func (p *Pages) cart(ctx context.Context, who web.Visitor) (shop.PricedCart, error) {
	if who.Cart != "" {
		if b, err := p.Shop.PricedCart(ctx, who.Cart); err != nil || b.State == shop.Open {
			return b, err
		}
	}
	return shop.PricedCart{ID: shop.NewCartID()}, nil
}

// offersGuest reports whether a visitor can order as the sample customer.
// Somebody who is signed in stays who they are.
func (p *Pages) offersGuest(who web.Visitor) bool {
	return p.Guest != nil && p.Storefront && who.Customer == ""
}

// showList shows the list as it is at this moment. If the button was pressed
// and it did not work, failed says why.
func (p *Pages) showList(w http.ResponseWriter, r *http.Request, failed error) error {
	v, err := p.look(r.Context(), r.PathValue("id"), p.Visitors.Read(r))
	switch {
	case shop.KindOf(err) == shop.NotFound:
		v = view{Title: "This link has ended", Text: "A list is kept for a day, and a restart of the shop can end it sooner. Go back to where you got the link, and ask for a new one."}
	case err != nil:
		v = view{Title: "The shop cannot look this up at the moment", Text: "Wait a moment, then try again.", Link: r.URL.EscapedPath(), Label: "Try again"}
	}
	status := http.StatusOK
	if err = cmp.Or(err, failed); err != nil {
		status = cmp.Or(web.Status[shop.KindOf(err)], http.StatusServiceUnavailable)
	}
	if v.Offer != nil && failed != nil {
		v.Alert = "That did not work. Try again."
		if status == http.StatusConflict {
			v.Alert = "This page was out of date. Look at the list again."
		}
	}
	if status == http.StatusServiceUnavailable {
		slog.WarnContext(r.Context(), "a list could not be shown or taken", "problem", shop.KindOf(err), "error", cmp.Or(errors.Unwrap(err), err))
		w.Header().Set("Retry-After", "5")
	}
	if v.Offer == nil && v.Link == "" {
		v.Link, v.Label = "/", "To the shop"
	}
	return show(w, status, "list", v)
}

// look finds out in which state a list is for this visitor.
func (p *Pages) look(ctx context.Context, id string, who web.Visitor) (view, error) {
	list, err := p.Shop.AgentCart(ctx, id)
	if err != nil {
		return view{}, err
	}
	switch list.State {
	case shop.Ordered:
		return view{Title: "This list was ordered", Text: "The helper or assistant that made it can see that now."}, nil
	case shop.Canceled:
		return view{Title: "This list has ended", Text: "Your cart and your orders stay as they are. If you still want something, go back to where you got the link, and ask for a new list."}, nil
	}
	mine, err := p.cart(ctx, who)
	if err != nil {
		return view{}, err
	}
	taken, after, err := preview(ctx, list, mine)
	items := lines(list, taken)
	switch {
	case len(items) == 0:
		return view{Title: "There is nothing on this list", Text: "Go back to where you got the link, and ask for something."}, nil
	case shop.KindOf(err) == shop.CartEmpty:
		return view{Title: "Everything on this list is sold out", Text: "Go back to where you got the link, and ask for something else.", Items: items}, nil
	case shop.KindOf(err) == shop.Invalid:
		return p.toCart(view{Title: "Your cart is full", Text: err.Error() + " Take something out, then open this link again.", Items: items}), nil
	case err != nil:
		return view{}, err
	case slices.Contains(mine.From, list.ID) && slices.Equal(after.Lines, mine.Lines):
		return p.toCart(view{Title: "This is in your cart", Text: "Nothing is ordered yet. You do that in the shop.", Items: items}), nil
	}
	return view{
		Title: "This was picked for you",
		Text:  "It goes into your cart first. Nothing is ordered until you do it yourself.",
		Items: items,
		Offer: &offer{
			Version: list.Version,
			Rest:    len(items) > len(taken.Items),
			Guest:   p.offersGuest(who),
			Mine:    mine,
			Adds:    after.Sums.Subtotal - mine.Sums.Subtotal,
			Sums:    after.Sums,
		},
	}, nil
}

// toCart adds the way to the cart. Without a storefront there is no page for it.
func (p *Pages) toCart(v view) view {
	v.Link, v.Label = "/cart.html", "To the cart"
	if !p.Storefront {
		v.Text, v.Link, v.Label = "The pages of the shop are not running, so you cannot order yet.", "/api/", "How to start them"
	}
	return v
}

// lines returns what goes into the cart, and after it the rest of the list.
func lines(list, taken shop.PricedCart) []item {
	var items []item
	for _, i := range taken.Items {
		items = append(items, item{Item: i})
	}
	for _, i := range list.Items {
		if !slices.ContainsFunc(taken.Lines, func(l shop.Line) bool { return l.Product == i.Product.ID }) {
			items = append(items, item{Item: i, Gone: true})
		}
	}
	return items
}

// preview presses the button on a copy of the two carts. So the page shows what
// goes into the cart, and what that costs, by the rules of the shop and not by
// rules of its own.
func preview(ctx context.Context, list, mine shop.PricedCart) (taken, after shop.PricedCart, err error) {
	c := copies{carts: map[string]shop.Cart{list.ID: list.Cart, mine.ID: mine.Cart}}
	for _, i := range slices.Concat(list.Items, mine.Items) {
		c.products = append(c.products, i.Product)
	}
	s := shop.Shop{Catalogue: c, Carts: c}
	if err = s.TakeOver(ctx, list.ID, list.Version, mine.ID); err == nil {
		taken, err = s.PricedCart(ctx, list.ID)
	}
	if err == nil {
		after, err = s.PricedCart(ctx, mine.ID)
	}
	return taken, after, err
}

// copies holds two carts and the products in them.
type copies struct {
	shop.Catalogue
	products []shop.Product
	carts    map[string]shop.Cart
}

func (c copies) Lookup(context.Context, []string) ([]shop.Product, error) {
	return slices.Clone(c.products), nil // the shop deletes what it did not ask for from the answer
}

func (c copies) Cart(_ context.Context, id string) (shop.Cart, error) { return c.carts[id], nil }

func (c copies) SaveCart(_ context.Context, changed shop.Cart) (shop.Cart, error) {
	c.carts[changed.ID] = changed
	return changed, nil
}
