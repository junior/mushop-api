package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// The parts of the shop, each with a service behind it. Package shop says what
// their methods do.
type (
	catalogue struct{ products, pictures *remote }
	carts     struct{ *remote }
	customers struct{ *remote }
	orders    struct{ *remote }
)

type productList struct {
	Products []shop.Product `json:"products"`
}

type orderList struct {
	Orders []shop.Order `json:"orders"`
}

const (
	maxPages    = 100
	maxPicture  = 8 << 20          // bytes
	pictureTime = 30 * time.Second // the visitor gets no more time either
)

// Search asks for one page after the other if nobody has set a limit, because
// half a list looks like a whole one.
func (s catalogue) Search(ctx context.Context, q shop.Query) (shop.Page, error) {
	ctx, cancel := context.WithTimeout(ctx, quick) // for all pages together
	defer cancel()
	c := call{what: "GET /products"}
	var before []shop.Product
	for range maxPages {
		c.query = parameters(q)
		page, err := ask(ctx, s.products, c, func(p shop.Page) error {
			return cmp.Or(checkProducts(p.Products), want(q.Limit == 0 || len(p.Products) <= q.Limit, "there are more products than were asked for"))
		})
		if err != nil {
			return shop.Page{}, err
		}
		page.Products = append(before, page.Products...)
		if q.Limit > 0 || page.Next == "" {
			return page, nil
		}
		before, q.Cursor = page.Products, page.Next
	}
	return shop.Page{}, s.products.report(ctx, c, errors.New("the list of products does not end"))
}

// parameters writes a query for an address. What is not set is left out.
func parameters(q shop.Query) url.Values {
	v := url.Values{"category": q.Categories}
	set := func(name string, value any, given bool) {
		if given {
			v.Set(name, fmt.Sprint(value))
		}
	}
	set("q", q.Words, q.Words != "")
	set("min", q.Min, q.Min > 0)
	if q.Max != nil {
		set("max", *q.Max, true)
	}
	set("limit", q.Limit, q.Limit > 0)
	set("cursor", q.Cursor, q.Cursor != "")
	return v
}

func (s catalogue) Lookup(ctx context.Context, ids []string) ([]shop.Product, error) {
	c := call{what: "GET /lookup", query: url.Values{"id": ids}}
	found, err := ask(ctx, s.products, c, func(l productList) error { return checkProducts(l.Products) })
	return found.Products, err
}

// Image returns a picture that is still coming in. When the answer has begun,
// the picture gets more time, because the line of the visitor can be slow.
func (s catalogue) Image(ctx context.Context, name string) (shop.Image, error) {
	c := call{what: "GET /images/{id}", id: name, stream: true}
	limit, tries := s.pictures.patience(c)
	ctx, cancel := context.WithCancelCause(ctx)
	late := time.AfterFunc(limit, func() { cancel(context.DeadlineExceeded) })
	end := func() { late.Stop(); cancel(nil) }
	res, _, err := s.pictures.send(ctx, c, tries)
	if err == nil && res.ContentLength > maxPicture {
		err = errTooLarge
	}
	if err = s.pictures.report(ctx, c, err); err != nil {
		end() // this also closes the connection of an answer that nobody reads
		return shop.Image{}, err
	}
	late.Reset(pictureTime)
	return shop.Image{Size: max(0, res.ContentLength), Body: &picture{res.Body, maxPicture, end}}, nil
}

// picture is the body of a picture.
type picture struct {
	body io.ReadCloser
	left int64  // how many bytes may still come
	end  func() // ends the call
}

func (p *picture) Read(b []byte) (int, error) {
	n, err := p.body.Read(b)
	if p.left -= int64(n); p.left < 0 {
		return 0, errTooLarge
	}
	if err != nil {
		err = web.Reason(err)
	}
	return n, err
}

func (p *picture) Close() error {
	defer p.end()
	return p.body.Close()
}

func (s carts) Cart(ctx context.Context, id string) (shop.Cart, error) {
	return ask(ctx, s.remote, call{what: "GET /carts/{id}", id: id}, func(got shop.Cart) error { return checkCart(got, id) })
}

func (s carts) SaveCart(ctx context.Context, c shop.Cart) (shop.Cart, error) {
	return ask(ctx, s.remote, call{what: "PUT /carts/{id}", id: c.ID, body: c}, func(saved shop.Cart) error {
		return cmp.Or(checkCart(saved, c.ID), want(saved.Version != c.Version, "a saved cart needs a new version"))
	})
}

func (s customers) Register(ctx context.Context, n shop.NewCustomer) (shop.Customer, error) {
	return ask(ctx, s.remote, call{what: "POST /customers", body: n}, checkCustomer)
}

func (s customers) SignIn(ctx context.Context, l shop.Login) (shop.Customer, error) {
	return ask(ctx, s.remote, call{what: "POST /sign-in", body: l}, checkCustomer)
}

func (s customers) Customer(ctx context.Context, id string) (shop.Customer, error) {
	return ask(ctx, s.remote, call{what: "GET /customers/{id}", id: id}, func(got shop.Customer) error {
		return want(got.ID == id, "the answer is another customer")
	})
}

func (s customers) SetAddress(ctx context.Context, id string, a *shop.Address) (shop.Customer, error) {
	return ask(ctx, s.remote, replace("/customers/{id}/address", id, a), func(got shop.Customer) error {
		return want(got.ID == id && (got.Address == nil) == (a == nil), "the answer is another customer or has another address")
	})
}

func (s customers) SetCard(ctx context.Context, id string, c *shop.Card) (shop.Customer, error) {
	return ask(ctx, s.remote, replace("/customers/{id}/card", id, c), func(got shop.Customer) error {
		return want(got.ID == id && (got.Card == nil) == (c == nil), "the answer is another customer or has another card")
	})
}

// replace stores something for a customer, or removes what is there if v is nil.
func replace[T any](path, id string, v *T) call {
	if v == nil {
		return call{what: "DELETE " + path, id: id}
	}
	return call{what: "PUT " + path, id: id, body: v}
}

func (s orders) Place(ctx context.Context, n shop.NewOrder) (shop.Order, error) {
	return ask(ctx, s.remote, call{what: "POST /orders", body: n}, func(o shop.Order) error {
		return cmp.Or(checkOrders(o), want(o.Cart == n.Cart && o.Customer.ID == n.Customer.ID, "the answer is another order"))
	})
}

func (s orders) Order(ctx context.Context, id string) (shop.Order, error) {
	return ask(ctx, s.remote, call{what: "GET /orders/{id}", id: id}, func(o shop.Order) error { return want(o.ID == id, "the answer is another order") })
}

func (s orders) OrdersOf(ctx context.Context, customer string) ([]shop.Order, error) {
	c := call{what: "GET /orders", query: url.Values{"customer": {customer}}}
	list, err := ask(ctx, s.remote, c, func(l orderList) error {
		return cmp.Or(want(l.Orders != nil, "there is no list of orders"), checkOrders(l.Orders...))
	})
	return list.Orders, err
}

// want returns an error that says what is wrong, unless ok.
func want(ok bool, wrong string) error {
	if ok {
		return nil
	}
	return errors.New(wrong)
}

// checkProducts looks at the ids too: a product with an id that the shop does
// not let through could be seen and never opened.
func checkProducts(list []shop.Product) error {
	for i, p := range list {
		if !shop.ValidID(p.ID) || p.Title == "" || p.Price < 0 {
			return fmt.Errorf("product %d of the list needs an id that fits into an address, a title and a price in cents", i+1)
		}
		list[i].Stock = max(0, p.Stock) // some shops count what they still owe
	}
	return want(list != nil, "there is no list of products")
}

func checkOrders(list ...shop.Order) error {
	for _, o := range list {
		if !shop.ValidID(o.ID) {
			return errors.New("an order needs an id that fits into an address")
		}
	}
	return nil
}

// checkCustomer is for somebody who has just signed in. Their id goes into the
// cookie, where a dot ends it.
func checkCustomer(c shop.Customer) error {
	return want(shop.ValidID(c.ID) && !strings.Contains(c.ID, "."), "a customer needs an id that fits into an address, without dots")
}

// checkCart looks at a cart that a service has sent. If this program is the
// service, it looks at a cart before it saves it.
func checkCart(c shop.Cart, id string) error {
	for _, l := range c.Lines {
		if !shop.ValidID(l.Product) || l.Quantity < 1 || l.Quantity > shop.MaxQuantity {
			return fmt.Errorf("a line needs the id of a product and a quantity from 1 to %d", shop.MaxQuantity)
		}
	}
	return want(c.ID == id && len(c.Lines) <= shop.MaxLines, "the cart has another id or too many lines")
}
