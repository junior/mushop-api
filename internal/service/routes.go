package service

import (
	"cmp"
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// Routes returns the calls with which this program plays one part of the shop
// for another copy of itself. It believes whoever calls, so only the shop may
// reach it, never a visitor.
func Routes(part string, s *shop.Shop) []web.Route {
	switch part {
	case "catalogue":
		return []web.Route{
			{Pattern: "GET /products", Handler: answer(200, func(r *http.Request) (any, error) { return search(r, s) })},
			{Pattern: "GET /lookup", Handler: answer(200, func(r *http.Request) (any, error) {
				found, err := s.Lookup(r.Context(), r.URL.Query()["id"])
				return productList{found}, err
			})},
			{Pattern: "GET /images/{name}", Handler: image(s)},
		}
	case "cart":
		return []web.Route{
			{Pattern: "GET /carts/{id}", Handler: get(s.Carts.Cart)},
			{Pattern: "PUT /carts/{id}", Handler: put(200, func(ctx context.Context, id string, c shop.Cart) (shop.Cart, error) {
				if err := checkCart(c, id); err != nil {
					return c, invalid("This cart cannot be saved: " + err.Error() + ".")
				}
				return s.Carts.SaveCart(ctx, c)
			})},
		}
	case "customer":
		return []web.Route{
			{Pattern: "POST /customers", Handler: post(201, s.Register)},
			{Pattern: "POST /sign-in", Handler: post(200, s.Customers.SignIn)},
			{Pattern: "GET /customers/{id}", Handler: get(s.Customers.Customer)},
			{Pattern: "PUT /customers/{id}/address", Handler: put(200, s.SetAddress)},
			{Pattern: "PUT /customers/{id}/card", Handler: put(200, func(ctx context.Context, id string, c shop.Card) (shop.Customer, error) {
				return s.SetCard(ctx, id, c.LastFour, c.Expires)
			})},
			{Pattern: "DELETE /customers/{id}/address", Handler: get(func(ctx context.Context, id string) (shop.Customer, error) {
				return s.Customers.SetAddress(ctx, id, nil)
			})},
			{Pattern: "DELETE /customers/{id}/card", Handler: get(func(ctx context.Context, id string) (shop.Customer, error) {
				return s.Customers.SetCard(ctx, id, nil)
			})},
		}
	case "order":
		return []web.Route{
			{Pattern: "POST /orders", Handler: post(201, func(ctx context.Context, n shop.NewOrder) (shop.Order, error) {
				if !shop.ValidID(n.Cart) || !shop.ValidID(n.Customer.ID) || len(n.Items) == 0 {
					return shop.Order{}, invalid("An order needs a cart, a customer and products.")
				}
				return s.Orders.Place(ctx, n)
			})},
			{Pattern: "GET /orders/{id}", Handler: get(s.Orders.Order)},
			{Pattern: "GET /orders", Handler: answer(200, func(r *http.Request) (any, error) {
				customer := r.URL.Query().Get("customer")
				if !shop.ValidID(customer) {
					return nil, invalid("Say whose orders you want, with ?customer=ID.")
				}
				list, err := s.OrdersOf(r.Context(), customer)
				return orderList{list}, err
			})},
		}
	}
	return nil
}

// answer makes a handler out of a function.
func answer(code int, f func(*http.Request) (any, error)) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		if strings.Contains(r.Pattern, "{id}") && !shop.ValidID(r.PathValue("id")) {
			return notFound()
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxJSON)
		v, err := f(r)
		if shop.KindOf(err) == shop.SignedOut { // that is for visitors: the shop has to hear that there is no such customer
			return notFound()
		}
		if err != nil {
			return err
		}
		return web.JSON(w, code, v)
	}
}

// get is for a function that needs an id, put for one that needs a body as
// well, and post for one that needs only a body.
func get[T any](f func(ctx context.Context, id string) (T, error)) web.Handler {
	return answer(200, func(r *http.Request) (any, error) { return f(r.Context(), r.PathValue("id")) })
}

func put[In, Out any](code int, f func(ctx context.Context, id string, in In) (Out, error)) web.Handler {
	return answer(code, func(r *http.Request) (any, error) {
		var in In
		if err := web.Read(r, &in); err != nil {
			return nil, err
		}
		return f(r.Context(), r.PathValue("id"), in)
	})
}

func post[In, Out any](code int, f func(ctx context.Context, in In) (Out, error)) web.Handler {
	return put(code, func(ctx context.Context, _ string, in In) (Out, error) { return f(ctx, in) })
}

func search(r *http.Request, s *shop.Shop) (shop.Page, error) {
	v := r.URL.Query()
	var wrong error
	number := func(name string, bits int) int64 {
		n, err := strconv.ParseInt(cmp.Or(v.Get(name), "0"), 10, bits)
		if err != nil {
			wrong = invalid("The parameter " + name + " has to be a whole number.")
		}
		return n
	}
	q := shop.Query{
		Words:      v.Get("q"),
		Categories: v["category"],
		Min:        shop.Cents(number("min", 64)),
		Limit:      int(number("limit", 32)),
		Cursor:     v.Get("cursor"),
	}
	if v.Get("max") != "" {
		q.Max = new(shop.Cents(number("max", 64)))
	}
	if wrong != nil {
		return shop.Page{}, wrong
	}
	return s.Search(r.Context(), q)
}

func image(s *shop.Shop) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		name := r.PathValue("name")
		i, err := s.Image(r.Context(), name)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", shop.PictureType(name))
		return web.Picture(w, i)
	}
}

func invalid(message string) error { return &shop.Problem{Kind: shop.Invalid, Message: message} }

func notFound() error {
	return &shop.Problem{Kind: shop.NotFound, Message: "There is nothing with this id."}
}
