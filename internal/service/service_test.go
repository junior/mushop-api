package service

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/config"
	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/trace"
	"github.com/junior/mushop-api/internal/web"
)

// Nothing with "secret" in it, and no port, may get into the log.
const (
	cart  = "p_secret"
	who   = "c_secret"
	typed = "secret words"

	powder = "MU-111"
	feeder = "MU-141"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	m.Run()
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantKind(t *testing.T, err error, want shop.Kind) {
	t.Helper()
	if got := shop.KindOf(err); got != want {
		t.Errorf("got %q (%v), want %q", got, err, want)
	}
}

type services map[string]http.Handler

// testShop is a copy of the shop, with services in the memory of the test. So it
// works with the clock of synctest.
type testShop struct {
	*shop.Shop
	metrics      *web.Metrics
	opened, open atomic.Int32 // connections to the services
}

// newShop returns a shop in which these services answer. The other parts are
// sample data.
func newShop(t *testing.T, parts services) *testShop {
	f := &testShop{Shop: sample.New(), metrics: web.NewMetrics()}
	addresses := map[string]*url.URL{}
	for part := range parts {
		addresses[part] = &url.URL{Scheme: "http", Host: "secret-" + part + ".example.com:4711", Path: "/secret/path"}
	}
	Use(f.Shop, addresses, f.metrics)
	for part, h := range parts {
		server := httptest.NewTestServer(t, http.StripPrefix("/secret/path", h))
		server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			switch state {
			case http.StateNew:
				f.opened.Add(1)
				f.open.Add(1)
			case http.StateClosed, http.StateHijacked:
				f.open.Add(-1)
			}
		}
		var remotes []*remote
		switch part {
		case "catalogue":
			remotes = []*remote{f.Catalogue.(catalogue).products, f.Catalogue.(catalogue).pictures}
		case "cart":
			remotes = []*remote{f.Carts.(carts).remote}
		case "customer":
			remotes = []*remote{f.Customers.(customers).remote}
		case "order":
			remotes = []*remote{f.Orders.(orders).remote}
		}
		for _, r := range remotes {
			r.client.Transport.(*http.Transport).DialContext = server.Client().Transport.(*http.Transport).DialContext
		}
	}
	return f
}

// counted returns how many calls to a part had this result.
func (f *testShop) counted(part, result string) (n int) {
	w := httptest.NewRecorder()
	f.metrics.ServeHTTP(w, nil)
	_, after, _ := strings.Cut(w.Body.String(), fmt.Sprintf("mushop_service_calls_total{part=%q,result=%q} ", part, result))
	fmt.Sscan(after, &n)
	return n
}

// play is a service: this program with one part of a shop.
func play(part string, s *shop.Shop) http.Handler {
	mux := http.NewServeMux()
	web.Mount(mux, "/", Routes(part, s))
	return web.Observed(web.NewMetrics(), mux)
}

func playAll(s *shop.Shop) services {
	all := services{}
	for _, part := range config.Parts {
		all[part] = play(part, s)
	}
	return all
}

func TestAShoppingTripWithFourServices(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, back := t.Context(), sample.New() // it is behind all four services
		s, filled := newShop(t, playAll(back)), map[string]bool{}

		equal := func(what string, got, want any) {
			t.Helper()
			look(reflect.ValueOf(got), filled)
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(want)
			if string(a) != string(b) {
				t.Errorf("%s:\ngot  %s\nwant %s", what, a, b)
			}
		}
		// same asks the shop with the services, and the sample data directly.
		same := func(what string, ask func(*shop.Shop) (any, error)) {
			t.Helper()
			got, err := ask(s.Shop)
			want, wantErr := ask(back)
			equal(what, got, want)
			if shop.KindOf(err) != shop.KindOf(wantErr) {
				t.Errorf("%s: got %v, want %v", what, err, wantErr)
			}
		}

		// Without any one of these, one of the two pages is another one.
		query := shop.Query{Words: "bowl & soft", Categories: []string{"Bowls", "Brushes"}, Min: 9_00, Max: new(shop.Cents(20_00)), Limit: 1}
		second := query
		second.Cursor = "1"
		for what, q := range map[string]shop.Query{"all products": {}, "a search": query, "its second page": second, "what costs nothing": {Max: new(shop.Cents(0))}, "a wrong cursor": {Cursor: "x"}} {
			same(what, func(s *shop.Shop) (any, error) { return s.Search(ctx, q) })
		}
		for _, id := range []string{powder, "MU-000", "../" + powder} {
			same("product "+id, func(s *shop.Shop) (any, error) { return s.Product(ctx, id) })
		}
		for _, name := range []string{powder + ".svg", "MU-231.svg", "MU-000.svg", "../products.json"} {
			same("picture "+name, func(s *shop.Shop) (any, error) {
				i, err := s.Image(ctx, name)
				if err != nil {
					return nil, err
				}
				defer i.Body.Close()
				data, err := io.ReadAll(i.Body)
				return fmt.Sprintf("%d bytes: %s", i.Size, data), err
			})
		}

		mine := func(s *shop.Shop) (any, error) { return s.PricedCart(ctx, cart) }
		same("a cart that was never saved", mine)
		must(t, s.AddToCart(ctx, cart, powder, 2))
		must(t, s.SetQuantity(ctx, cart, feeder, 1))
		same("my cart", mine)

		const password = " r\u00eeght: "
		anna, err := s.Register(ctx, shop.NewCustomer{Username: "anna", Password: password, FirstName: "Anna", LastName: "Lee", Email: "anna@example.com"})
		must(t, err)
		_, err = s.Register(ctx, shop.NewCustomer{Username: "anna", Password: "x", FirstName: "Another", LastName: "Anna"})
		wantKind(t, err, shop.NameTaken)
		_, err = s.Customers.SignIn(ctx, shop.Login{Username: "anna", Password: "wrong"})
		wantKind(t, err, shop.WrongLogin)
		again, err := s.Customers.SignIn(ctx, shop.Login{Username: "anna", Password: password})
		must(t, err)
		equal("who has signed in", again, anna)
		me := func(s *shop.Shop) (any, error) { return s.Customers.Customer(ctx, anna.ID) }
		same("a new customer", me)
		home := shop.Address{Number: "1", Street: "Meep St", City: "Meepville", Postcode: "00000", Country: "USA"}
		_, err = s.SetAddress(ctx, anna.ID, home)
		must(t, err)
		_, err = s.SetCard(ctx, anna.ID, "4000 0000 0000 0002", "12/30")
		must(t, err)
		same("a customer with an address and a card", me)
		_, err = s.PlaceOrder(ctx, anna.ID, cart)
		wantKind(t, err, shop.CardRefused)
		_, err = s.Customers.SetCard(ctx, anna.ID, nil)
		must(t, err)
		same("a customer without a card", me)
		_, err = s.Customers.SetAddress(ctx, anna.ID, nil)
		must(t, err)
		same("a customer without an address", me)
		_, err = s.SetAddress(ctx, anna.ID, home)
		must(t, err)
		again, err = s.SetCard(ctx, anna.ID, "4111 1111 1111 1111", "12/30")
		must(t, err)
		equal("what I have typed", again, shop.Customer{
			ID: anna.ID, Username: "anna", FirstName: "Anna", LastName: "Lee", Email: "anna@example.com",
			Address: &home, Card: &shop.Card{LastFour: "1111", Expires: "12/30"},
		})

		picked, err := s.FillAgentCart(ctx, "", []shop.Line{{Product: powder, Quantity: 1}, {Product: "MU-201", Quantity: 3}})
		must(t, err)
		list := func(s *shop.Shop) (any, error) { return s.AgentCart(ctx, picked.ID) }
		same("the list of an agent", list)
		must(t, s.TakeOver(ctx, picked.ID, picked.Version, cart))
		same("the list when I have taken it", list)
		same("my cart with the list", mine)

		before, err := s.PricedCart(ctx, cart)
		must(t, err)
		o, err := s.PlaceOrder(ctx, anna.ID, cart)
		must(t, err)
		stored, err := back.Order(ctx, anna.ID, o.ID)
		must(t, err)
		for i, it := range before.Items { // the sample keeps what an order shows
			before.Items[i].Product = shop.Product{ID: it.Product.ID, Title: it.Product.Title, Price: it.Product.Price}
		}
		equal("what the service got", stored.NewOrder, shop.NewOrder{Cart: cart, Customer: again, Items: before.Items, Sums: before.Sums})
		equal("the order that I got", o, stored)
		same("the order", func(s *shop.Shop) (any, error) { return s.Order(ctx, anna.ID, o.ID) })
		same("my cart after the order", mine)
		same("the list after the order", list)
		if b, err := s.AgentCart(ctx, picked.ID); err != nil || b.State != shop.Ordered || b.Order != o.ID {
			t.Errorf("the agent sees %+v, %v", b.Cart, err)
		}
		wantKind(t, s.AddToCart(ctx, cart, powder, 1), shop.CartClosed)
		if again, err := s.PlaceOrder(ctx, anna.ID, cart); err != nil || again.ID != o.ID {
			t.Errorf("the same cart again: %s, %v, and not %s", again.ID, err, o.ID)
		}

		time.Sleep(10 * time.Second)
		must(t, s.AddToCart(ctx, "p_second", feeder, 1))
		_, err = s.PlaceOrder(ctx, anna.ID, "p_second")
		must(t, err)
		same("both orders", func(s *shop.Shop) (any, error) { return s.OrdersOf(ctx, anna.ID) })
		all, err := s.OrdersOf(ctx, anna.ID)
		if err != nil || len(all) != 2 || all[0].Shipped || !all[1].Shipped {
			t.Errorf("want the new order first and the old one shipped: %+v, %v", all, err)
		}
		same("the orders of nobody", func(s *shop.Shop) (any, error) { return s.OrdersOf(ctx, "c_nobody") })
		_, err = s.Order(ctx, "c_nobody", o.ID)
		wantKind(t, err, shop.NotFound)

		for field, ok := range filled {
			if !ok {
				t.Errorf("%s was empty on the whole trip, so nobody knows whether it gets lost", field)
			}
		}
	})
}

// look notes which fields of the types of the shop are filled.
func look(v reflect.Value, filled map[string]bool) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		look(v.Elem(), filled)
	case reflect.Slice:
		for i := range v.Len() {
			look(v.Index(i), filled)
		}
	case reflect.Struct:
		for field, value := range v.Fields() {
			if name := v.Type().String() + "." + field.Name; strings.HasPrefix(name, "shop.") {
				filled[name] = filled[name] || !value.IsZero()
				look(value, filled)
			}
		}
	}
}

// shelf is a catalogue that shows seven products at once, whoever asks.
type shelf struct{ shop.Catalogue }

func (s shelf) Search(ctx context.Context, q shop.Query) (shop.Page, error) {
	q.Limit = 7
	return s.Catalogue.Search(ctx, q)
}

func TestACatalogueThatOnlyHasPages(t *testing.T) {
	want, err := sample.NewCatalogue().Search(t.Context(), shop.Query{})
	must(t, err)
	s := newShop(t, services{"catalogue": play("catalogue", &shop.Shop{Catalogue: shelf{sample.NewCatalogue()}})})
	if got, err := s.Search(t.Context(), shop.Query{}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %d of %d products, or in another order: %v", len(got.Products), len(want.Products), err)
	}
}

func TestAStockBelowZeroIsSoldOut(t *testing.T) {
	s := newShop(t, services{"catalogue": say(200, `{"products":[{"id":"`+powder+`","title":"One","price":100,"stock":-2}]}`)})
	if p, err := s.Product(t.Context(), powder); err != nil || p.Stock != 0 {
		t.Errorf("the stock is %d, %v", p.Stock, err)
	}
}

// The kinds are those of the table in docs/services.md.
func TestARefusalArrivesIfItBelongsToTheCall(t *testing.T) {
	ctx := t.Context()
	for kind := range web.Status {
		why := &shop.Problem{Kind: kind, Message: "This is why.", Product: powder}
		refuse := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { web.Problem(w, r, why) })
		s := newShop(t, services{"catalogue": refuse, "cart": refuse, "customer": refuse, "order": refuse})
		for call, c := range map[string]struct {
			err  error
			fits []shop.Kind // besides unavailable
		}{
			"search":         {only(s.Catalogue.Search(ctx, shop.Query{})), []shop.Kind{shop.Invalid}},
			"look up":        {only(s.Catalogue.Lookup(ctx, []string{powder})), nil},
			"show a picture": {only(s.Catalogue.Image(ctx, "a.svg")), []shop.Kind{shop.NotFound}},
			"see a cart":     {only(s.Carts.Cart(ctx, cart)), nil},
			"save a cart":    {only(s.Carts.SaveCart(ctx, shop.Cart{ID: cart})), []shop.Kind{shop.Invalid, shop.Changed}},
			"register":       {only(s.Customers.Register(ctx, shop.NewCustomer{})), []shop.Kind{shop.Invalid, shop.NameTaken}},
			"sign in":        {only(s.Customers.SignIn(ctx, shop.Login{})), []shop.Kind{shop.WrongLogin}},
			"see a customer": {only(s.Customers.Customer(ctx, who)), []shop.Kind{shop.NotFound}},
			"move":           {only(s.Customers.SetAddress(ctx, who, &shop.Address{})), []shop.Kind{shop.Invalid, shop.NotFound}},
			"move out":       {only(s.Customers.SetAddress(ctx, who, nil)), []shop.Kind{shop.NotFound}},
			"add a card":     {only(s.Customers.SetCard(ctx, who, &shop.Card{})), []shop.Kind{shop.Invalid, shop.NotFound}},
			"remove a card":  {only(s.Customers.SetCard(ctx, who, nil)), []shop.Kind{shop.NotFound}},
			"order":          {only(s.Orders.Place(ctx, shop.NewOrder{Cart: cart})), []shop.Kind{shop.Invalid, shop.CardRefused, shop.CartClosed, shop.SoldOut}},
			"see an order":   {only(s.Orders.Order(ctx, "1")), []shop.Kind{shop.NotFound}},
			"see orders":     {only(s.Orders.OrdersOf(ctx, who)), nil},
		} {
			got, ok := errors.AsType[*shop.Problem](c.err)
			switch {
			case !ok:
				t.Errorf("%s, %s: got %v", call, kind, c.err)
			case kind != shop.Unavailable && !slices.Contains(c.fits, kind): // for example that a name is taken when somebody orders
				if got.Kind != shop.Unavailable || !strings.Contains(got.Message, "does not answer") {
					t.Errorf("%s, %s: got %+v, but this does not belong to the call", call, kind, got)
				}
			case got.Kind == shop.SignedOut && kind == shop.NotFound: // the service has forgotten the customer
			case got.Kind != kind || got.Message != why.Message || got.Product != why.Product:
				t.Errorf("%s, %s: got %+v", call, kind, got)
			}
		}
	}
}

func TestSomebodyTheServiceHasForgottenSignsInAgain(t *testing.T) {
	c := newShop(t, services{"customer": play("customer", sample.New())}).Customers
	address := shop.Address{Number: "9", Street: "Lives Lane", City: "Purrville", Postcode: "12345", Country: "NLD"}
	card := shop.Card{LastFour: "1111", Expires: "12/39"}
	for _, err := range []error{
		only(c.Customer(t.Context(), who)),
		only(c.SetAddress(t.Context(), who, &address)), only(c.SetAddress(t.Context(), who, nil)),
		only(c.SetCard(t.Context(), who, &card)), only(c.SetCard(t.Context(), who, nil)),
	} {
		wantKind(t, err, shop.SignedOut)
	}
}

// silence is no answer until the caller has gone. The server sees that only when
// it has read the whole request.
func silence(_ http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	<-r.Context().Done()
}

func say(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

// first gives one answer, and rest all others.
func first(one, rest http.HandlerFunc) http.HandlerFunc {
	var calls atomic.Int32
	return func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			one(w, r)
			return
		}
		rest(w, r)
	}
}

func late(by time.Duration, answer http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(by)
		answer(w, r)
	}
}

// raw writes a text straight to the connection, so the answer can be broken.
func raw(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			panic(err)
		}
		defer c.Close()
		io.WriteString(c, text)
		io.Copy(io.Discard, c)
	}
}

func only[T any](_ T, err error) error { return err }

func TestAServiceThatMisbehaves(t *testing.T) {
	const (
		product  = `{"id":"P-1","title":"One","price":100,"stock":1}`
		products = `{"products":[` + product + `],"total":1`
		saved    = `{"id":"` + cart + `","version":"1","lines":[]}`
		me       = `"customer":{"id":"` + who + `"}`
	)
	order := shop.NewOrder{Cart: cart, Customer: shop.Customer{ID: who}, Items: []shop.Item{{}}}
	login, address, card := shop.Login{Username: typed}, shop.Address{Street: typed}, shop.Card{Expires: typed}
	do := map[string]func(ctx context.Context, s *shop.Shop) error{
		"search":     func(ctx context.Context, s *shop.Shop) error { return only(s.Search(ctx, shop.Query{Words: typed})) },
		"search one": func(ctx context.Context, s *shop.Shop) error { return only(s.Search(ctx, shop.Query{Limit: 1})) },
		"look":       func(ctx context.Context, s *shop.Shop) error { return only(s.Product(ctx, powder)) },
		"see cart":   func(ctx context.Context, s *shop.Shop) error { return only(s.PricedCart(ctx, cart)) },
		"add":        func(ctx context.Context, s *shop.Shop) error { return s.AddToCart(ctx, cart, powder, 1) },
		"sign in":    func(ctx context.Context, s *shop.Shop) error { return only(s.Customers.SignIn(ctx, login)) },
		"see me":     func(ctx context.Context, s *shop.Shop) error { return only(s.Customers.Customer(ctx, who)) },
		"move":       func(ctx context.Context, s *shop.Shop) error { return only(s.Customers.SetAddress(ctx, who, &address)) },
		"pay":        func(ctx context.Context, s *shop.Shop) error { return only(s.Customers.SetCard(ctx, who, &card)) },
		"order":      func(ctx context.Context, s *shop.Shop) error { return only(s.Orders.Place(ctx, order)) },
		"see order":  func(ctx context.Context, s *shop.Shop) error { return only(s.Order(ctx, who, "secret-1")) },
		"see orders": func(ctx context.Context, s *shop.Shop) error { return only(s.OrdersOf(ctx, who)) },
	}
	const away, no = shop.Unavailable, 0 * time.Second
	for _, c := range []struct {
		name, part, do string
		answer         http.HandlerFunc
		kind           shop.Kind
		says           string // in the log if the service is away, otherwise to the visitor
		calls          int32
		took           time.Duration
	}{
		{"silence", "catalogue", "search", silence, away, "deadline exceeded", 1, quick},
		{"silence when a cart is saved", "cart", "add", first(say(200, saved), silence), away, "deadline exceeded", 2, quick},
		{"silence at the customer desk", "customer", "see me", silence, away, "deadline exceeded", 1, slow},
		{"silence after an order", "order", "order", silence, away, "deadline exceeded", 1, slow},
		{"silence in the middle", "cart", "see cart", func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, saved[:9])
			http.NewResponseController(w).Flush()
			silence(w, r)
		}, away, "deadline exceeded", 1, quick},
		{"late", "cart", "see cart", late(quick-1, say(200, saved)), "", "", 1, quick - 1},
		{"away for a second, then silent", "catalogue", "search", first(late(time.Second, say(502, "")), silence), away, "deadline exceeded", 2, quick},

		{"away once", "catalogue", "search", first(say(503, ""), say(200, products+"}")), "", "", 2, no},
		{"away", "order", "see orders", say(504, typed), away, "status 504", 2, no},
		{"away when a cart is saved", "cart", "add", first(say(200, saved), say(503, "")), away, "status 503", 2, no},
		{"away at the customer desk", "customer", "sign in", say(503, ""), away, "status 503", 1, no},
		{"away in its own words", "customer", "sign in", say(503, `{"kind":"unavailable","message":"The customer desk is having lunch."}`), away, "status 503", 1, no},
		{"a mistake", "cart", "see cart", say(500, "panic: "+cart), away, "status 500", 1, no},
		{"a redirect", "catalogue", "search", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/"+typed, http.StatusFound) }, away, "status 302", 1, no},
		{"another address", "customer", "see me", say(404, "404 page not found"), away, "status 404", 1, no},
		{"the connection breaks", "order", "see orders", func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "{")
			http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}, away, "unexpected EOF", 2, no},
		{"another protocol", "cart", "see cart", raw("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: secret\r\n\r\n"), away, "speak HTTP", 2, no},
		{"no HTTP at all", "cart", "see cart", raw(typed + "\r\n"), away, "the connection failed", 2, no},
		{"a very long header", "catalogue", "search", raw("HTTP/1.1 200 OK\r\nX-Long: " + strings.Repeat("x", 65<<10) + "\r\n\r\n"), away, "the connection failed", 2, no},

		{"HTML", "catalogue", "search", say(200, "<html>"+typed), away, "not JSON", 1, no},
		{"JSON that is cut off", "catalogue", "search", say(200, products), away, "not JSON", 1, no},
		{"as large as possible", "catalogue", "search", say(200, products+strings.Repeat(" ", maxJSON-len(products)-1)+"}"), "", "", 1, no},
		{"too large", "catalogue", "search", say(200, products+strings.Repeat(" ", maxJSON-len(products))+"}"), away, "too large", 1, no},
		{"an answer that never ends", "catalogue", "search", func(w http.ResponseWriter, r *http.Request) {
			for r.Context().Err() == nil {
				w.Write(make([]byte, maxJSON/4))
				time.Sleep(100 * time.Millisecond)
			}
		}, away, "too large", 1, 400 * time.Millisecond},
		{"something else", "catalogue", "search", say(200, `{"status":"ok"}`), away, "no list of products", 1, no},
		{"a product without an id", "catalogue", "search", say(200, `{"products":[{"title":"One","price":1}]}`), away, "product 1", 1, no},
		{"a product with an odd id", "catalogue", "search", say(200, `{"products":[{"id":"a/b","title":"One","price":1}]}`), away, "product 1", 1, no},
		{"a product without a title", "catalogue", "search", say(200, `{"products":[{"id":"P-1","price":1}]}`), away, "product 1", 1, no},
		{"a product below nothing", "catalogue", "look", say(200, `{"products":[{"id":"`+powder+`","title":"One","price":-1}]}`), away, "product 1", 1, no},
		{"a price in dollars", "catalogue", "look", say(200, `{"products":[{"id":"`+powder+`","title":"One","price":4711.5}]}`), away, "/products/0/price", 1, no},
		{"products that nobody wanted", "catalogue", "look", say(200, products+"}"), shop.NotFound, "no such product", 1, no},
		{"more than was asked for", "catalogue", "search one", say(200, `{"products":[`+product+`,`+product+`]}`), away, "more products", 1, no},
		{"one page of many", "catalogue", "search one", say(200, products+`,"next":"more"}`), "", "", 1, no},
		{"a list that never ends", "catalogue", "search", say(200, products+`,"next":"more"}`), away, "does not end", 100, no},
		{"a slow list that never ends", "catalogue", "search", late(300*time.Millisecond, say(200, products+`,"next":"more"}`)), away, "deadline exceeded", 7, quick},

		{"another cart", "cart", "see cart", say(200, `{"id":"p_other","lines":[]}`), away, "another id", 1, no},
		{"less than nothing in a cart", "cart", "see cart", say(200, `{"id":"`+cart+`","lines":[{"product":"`+powder+`","quantity":-1}]}`), away, "quantity", 1, no},
		{"no new version", "cart", "add", say(200, saved), away, "new version", 2, no},

		{"another customer", "customer", "see me", say(200, `{"id":"c_other"}`), away, "another customer", 1, no},
		{"the address of another customer", "customer", "move", say(200, `{"id":"c_other","address":{}}`), away, "another customer", 1, no},
		{"the card of another customer", "customer", "pay", say(200, `{"id":"c_other","card":{}}`), away, "another customer", 1, no},
		{"an address that is not stored", "customer", "move", say(200, `{"id":"`+who+`"}`), away, "another address", 1, no},
		{"a card that is not stored", "customer", "pay", say(200, `{"id":"`+who+`"}`), away, "another card", 1, no},
		{"a customer without an id", "customer", "sign in", say(200, `{"username":"`+typed+`"}`), away, "needs an id", 1, no},
		{"a customer with a dot", "customer", "sign in", say(200, `{"id":"anna.lee"}`), away, "without dots", 1, no},
		{"a customer that is gone", "customer", "see me", say(404, `{"kind":"not-found"}`), shop.SignedOut, "Sign in again", 1, no},

		{"an order without an id", "order", "order", say(201, `{"cart":"`+cart+`",`+me+`}`), away, "needs an id", 1, no},
		{"an order for another cart", "order", "order", say(201, `{"id":"1","cart":"p_other",`+me+`}`), away, "another order", 1, no},
		{"an order for another customer", "order", "order", say(201, `{"id":"1","cart":"`+cart+`","customer":{"id":"c_other"}}`), away, "another order", 1, no},
		{"another order", "order", "see order", say(200, `{"id":"2",`+me+`}`), away, "another order", 1, no},
		{"no list of orders", "order", "see orders", say(200, `{}`), away, "no list of orders", 1, no},
		{"a list with an order without an id", "order", "see orders", say(200, `{"orders":[{`+me+`}]}`), away, "needs an id", 1, no},
		{"orders of another customer", "order", "see orders", say(200, `{"orders":[{"id":"1","customer":{"id":"c_other"}}]}`), away, "other customers", 1, no},

		{"a refusal", "order", "order", say(402, `{"kind":"card-refused","detail":"Try another card."}`), shop.CardRefused, "Try another card.", 1, no},
		{"a refusal without a word", "order", "order", say(402, `{"kind":"card-refused"}`), shop.CardRefused, "Try again.", 1, no},
		{"a kind that nobody knows", "order", "order", say(409, `{"kind":"tired","message":"`+typed+`"}`), away, "status 409", 1, no},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				s := newShop(t, services{c.part: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					c.answer(w, r)
				})})
				start := time.Now()
				err := do[c.do](t.Context(), s.Shop)
				if took := time.Since(start); took != c.took || calls.Load() != c.calls {
					t.Errorf("%d calls in %v, want %d in %v", calls.Load(), took, c.calls, c.took)
				}
				wantKind(t, err, c.kind)
				p, _ := errors.AsType[*shop.Problem](err)
				if p == nil {
					return
				}
				says := p.Message
				if c.kind == away {
					says = fmt.Sprint(p.Cause)
					if !strings.Contains(p.Message, strings.TrimSuffix(c.part, "ue")) {
						t.Errorf("%q does not say that it is about the %s", p.Message, c.part)
					}
					w := httptest.NewRecorder()
					if web.Problem(w, httptest.NewRequest("GET", "/", nil), err); w.Code != 503 {
						t.Errorf("the visitor gets a %d", w.Code)
					}
				}
				if !strings.Contains(says, c.says) || strings.Contains(says+p.Message, "secret") || strings.Contains(says, "4711") {
					t.Errorf("it says %q, want %q and nothing about addresses, ids or typed words", says, c.says)
				}
			})
		})
	}
}

func TestPicturesThatGoWrong(t *testing.T) {
	const chunk = 1 << 20
	send := func(w http.ResponseWriter, bytes int) {
		for ; bytes > 0; bytes -= chunk {
			w.Write(make([]byte, min(bytes, chunk)))
		}
	}
	for _, c := range []struct {
		name   string
		answer http.HandlerFunc
		kind   shop.Kind // when it is asked for
		broken string    // while it comes in
		took   time.Duration
	}{
		{"silence", silence, shop.Unavailable, "", quick},
		{"no such picture", say(404, `{"kind":"not-found"}`), shop.NotFound, "", 0},
		{"a size that is too large", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(maxPicture+1))
			send(w, maxPicture+1)
		}, shop.Unavailable, "", 0},
		{"as large as possible", func(w http.ResponseWriter, _ *http.Request) { send(w, maxPicture) }, "", "", 0},
		{"too large", func(w http.ResponseWriter, _ *http.Request) { send(w, maxPicture+1) }, "", "the answer is too large", 0},
		{"the connection breaks", func(w http.ResponseWriter, _ *http.Request) { send(w, 3*chunk); panic(http.ErrAbortHandler) }, "", "unexpected EOF", 0},
		{"silence in the middle", func(w http.ResponseWriter, r *http.Request) { send(w, 3*chunk); silence(w, r) }, "", "context deadline exceeded", pictureTime},
	} {
		for _, copies := range []int{1, 2} { // of the shop, one behind the other
			t.Run(fmt.Sprintf("%s, %d", c.name, copies), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					s, start := newShop(t, services{"catalogue": c.answer}), time.Now()
					if copies == 2 {
						s = newShop(t, services{"catalogue": play("catalogue", s.Shop)})
					}
					i, err := s.Image(t.Context(), "secret.svg")
					wantKind(t, err, c.kind)
					if err == nil {
						_, err = io.Copy(io.Discard, i.Body)
						i.Body.Close()
						if (err != nil) != (c.broken != "") || err != nil && copies == 1 && err.Error() != c.broken {
							t.Errorf("got %v, want %q", err, c.broken)
						}
						if i.Size != 0 {
							t.Errorf("nobody knows the size, and it says %d", i.Size)
						}
					}
					if took := time.Since(start); took != c.took {
						t.Errorf("it took %v, want %v", took, c.took)
					}
				})
			})
		}
	}
}

// file is a catalogue with one picture, which notes that it was closed.
type file struct {
	shop.Catalogue
	io.Reader
	closed bool
}

func (f *file) Image(context.Context, string) (shop.Image, error) { return shop.Image{Body: f}, nil }

func (f *file) Close() error { f.closed = true; return nil }

func TestAServiceClosesItsPictures(t *testing.T) {
	f := &file{Reader: strings.NewReader("<svg>")}
	service := play("catalogue", &shop.Shop{Catalogue: f})
	service.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/images/"+powder+".svg", nil))
	if !f.closed {
		t.Error("the file is still open")
	}
}

func TestAnOrderWhoseAnswerGotLostIsPlacedOnce(t *testing.T) {
	for name, lost := range map[string]int32{"the shop asks again": 1, "the customer clicks again": 2} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				back, ctx := sample.New(), t.Context()
				service := play("order", back)
				var placed atomic.Int32
				s := newShop(t, services{"order": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == "POST" && placed.Add(1) <= lost {
						service.ServeHTTP(httptest.NewRecorder(), r)
						panic(http.ErrAbortHandler)
					}
					service.ServeHTTP(w, r)
				})})
				guest, err := s.Customers.SignIn(ctx, sample.Guest)
				must(t, err)
				must(t, s.AddToCart(ctx, cart, powder, 1))
				o, err := s.PlaceOrder(ctx, guest.ID, cart)
				if lost == 2 {
					wantKind(t, err, shop.Unavailable)
					o, err = s.PlaceOrder(ctx, guest.ID, cart)
				}
				must(t, err)
				if all, _ := back.OrdersOf(ctx, guest.ID); len(all) != 1 || all[0].ID != o.ID || placed.Load() != lost+1 {
					t.Errorf("%d calls gave %d orders", placed.Load(), len(all))
				}
			})
		})
	}
}

func TestTwoPeopleChangeTheSameCart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		service, bothRead := play("cart", sample.New()), make(chan bool)
		one := newShop(t, services{"cart": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "PUT" {
				<-bothRead
			}
			service.ServeHTTP(w, r)
		})})
		two := newShop(t, services{"cart": service})
		done := make(chan error)
		go func() { done <- one.AddToCart(t.Context(), cart, powder, 1) }()
		synctest.Wait()
		must(t, two.AddToCart(t.Context(), cart, feeder, 1))
		close(bothRead)
		must(t, <-done)
		if n := one.counted("cart", "changed"); n != 1 {
			t.Errorf("%d changes met another one, so this test shows nothing", n)
		}
		if b, err := two.PricedCart(t.Context(), cart); err != nil || len(b.Lines) != 2 {
			t.Errorf("both put one thing into the cart, and it holds %+v, %v", b.Lines, err)
		}
	})
}

func TestConnectionsAreLimitedAndUsedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShop(t, services{"cart": late(time.Second/2, say(200, `{"id":"`+cart+`","lines":[]}`))})
		for range 2 {
			var visitors sync.WaitGroup
			for range 100 {
				visitors.Go(func() {
					if _, err := s.PricedCart(t.Context(), cart); err != nil {
						t.Error(err)
					}
				})
			}
			visitors.Wait()
		}
		if n := s.opened.Load(); n != 64 {
			t.Errorf("100 visitors at once, and 100 more, opened %d connections", n)
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if n := s.open.Load(); n != 0 {
			t.Errorf("%d connections are still open, and nobody needs them", n)
		}
	})
}

// Nobody waits for these answers any more, so their connections close at once.
// That no goroutine stays behind is what synctest checks at the end of a test.
func TestNothingIsLeftOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		impatient := newShop(t, services{"cart": http.HandlerFunc(silence)})
		visitor, leaves := context.WithCancel(t.Context())
		time.AfterFunc(time.Millisecond, leaves)
		impatient.PricedCart(visitor, cart)
		if n := impatient.counted("cart", "unavailable"); n != 0 {
			t.Error("the service had two seconds, and after one millisecond it counts as away")
		}

		// Somebody leaves in the middle of a picture that comes through two copies
		// of the shop.
		large := func(w http.ResponseWriter, r *http.Request) {
			w.Write(make([]byte, maxPicture))
			silence(w, r) // the picture never ends, so nobody can have all of it
		}
		behind := newShop(t, services{"catalogue": http.HandlerFunc(large)})
		front := newShop(t, services{"catalogue": play("catalogue", behind.Shop)})
		i, err := front.Image(t.Context(), powder+".svg")
		must(t, err)
		i.Body.Read(make([]byte, 1))
		i.Body.Close()

		tooLarge := newShop(t, services{"catalogue": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(2*maxPicture))
			large(w, r)
		})})
		_, err = tooLarge.Image(t.Context(), powder+".svg")
		wantKind(t, err, shop.Unavailable)

		synctest.Wait()
		for name, f := range map[string]*testShop{"impatient": impatient, "behind": behind, "front": front, "too large": tooLarge} {
			if n := f.open.Load(); n != 0 {
				t.Errorf("%s: %d connections are still open", name, n)
			}
		}
	})
}

func TestWhatAServiceIsAsked(t *testing.T) {
	var asked []string
	s := newShop(t, services{"cart": http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		h := r.Header
		asked = append(asked, strings.Join([]string{r.Method, r.URL.EscapedPath(), h.Get("Content-Type"), h.Get("X-Request-Id"), h.Get("Traceparent")}, " "))
	})})
	const parent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	ctx := trace.With(t.Context(), trace.IDs{Request: "request-1", Parent: parent})
	for _, id := range []string{"p_1", "a/b?c=d", "", ".", ".."} {
		s.Carts.Cart(ctx, id)
	}
	s.Carts.SaveCart(ctx, shop.Cart{ID: "p_1"})
	want := []string{"GET /carts/p_1  request-1 " + parent, "PUT /carts/p_1 application/json request-1 " + parent}
	if !reflect.DeepEqual(asked, want) {
		t.Errorf("the service was asked\n%q, want\n%q", asked, want)
	}
}

func TestAServiceChecksWhatComesIn(t *testing.T) {
	back := sample.New()
	for _, c := range []struct {
		part, call, body string
		status           int
		says             string
	}{
		{"cart", "PUT /carts/p_1", `{"id":"p_2","lines":[]}`, 400, "another id"},
		{"cart", "PUT /carts/p_1", `{"id":"p_1","lines":[{"product":"MU-111","quantity":100}]}`, 400, "quantity"},
		{"cart", "PUT /carts/p_1", `{"id":"p_1","lines":[{"product":"../MU","quantity":1}]}`, 400, "id of a product"},
		{"cart", "PUT /carts/p_1", `{"id":"p_1","lines":[` + strings.Repeat(`{"product":"MU-111","quantity":1},`, 50) + `{"product":"MU-111","quantity":1}]}`, 400, "too many lines"},
		{"cart", "PUT /carts/p_1", `{"id":"p_1","version":"old","lines":[]}`, 409, `"kind":"changed"`},
		{"cart", "PUT /carts/p_1", `{"id":`, 400, "not the JSON"},
		{"cart", "PUT /carts/p_1", strings.Repeat(" ", maxJSON+1), 413, "too large"},
		{"cart", "PUT /carts/p_1", `{"id":"p_1","lines":[]}`, 200, `"version":"`},
		{"cart", "GET /carts/..%2Fcarts", "", 404, `"kind":"not-found"`},
		{"cart", "DELETE /carts/p_1", "", 405, "GET or PUT"},
		{"cart", "GET /orders/1", "", 404, "no such call"},
		{"catalogue", "GET /products?q=&min=&max=&limit=&cursor=", "", 200, `"total":30`},
		{"catalogue", "GET /products?limit=many", "", 400, "limit"},
		{"catalogue", "GET /products?limit=9223372036854775807&cursor=1", "", 400, "limit"},
		{"catalogue", "GET /products?max=1.5", "", 400, "max"},
		{"catalogue", "GET /lookup", "", 200, `{"products":[]}`},
		{"catalogue", "GET /images/MU-111.svg", "", 200, "<svg"},
		{"catalogue", "GET /images/..%2Fproducts.json", "", 404, `"kind":"not-found"`},
		{"customer", "POST /customers", `{"username":"a:b","password":"x","firstName":"A","lastName":"B"}`, 400, "colon"},
		{"customer", "POST /customers", `{"username":"a","password":"x","firstName":"A","lastName":"B"}`, 201, `"id":"c_`},
		{"customer", "PUT /customers/c_1/address", `{"number":"1"}`, 400, "Enter the street"},
		{"customer", "GET /customers/c_1", "", 404, `"kind":"not-found"`},
		{"customer", "DELETE /customers/c_1/card", "", 404, `"kind":"not-found"`},
		{"order", "POST /orders", `{"cart":"p_1","customer":{"id":"c_1"},"items":[]}`, 400, "needs a cart"},
		{"order", "POST /orders", `{"customer":{"id":"c_1"},"items":[{}]}`, 400, "needs a cart"},
		{"order", "POST /orders", `{"cart":"p_1","items":[{}]}`, 400, "needs a cart"},
		{"order", "POST /orders", `{"cart":"p_1","customer":{"id":"c_1","card":{"lastFour":"1111"}},"items":[{}]}`, 201, `"placed":"`},
		{"order", "GET /orders", "", 400, "?customer="},
		{"order", "GET /orders/1", "", 404, `"kind":"not-found"`},
	} {
		method, address, _ := strings.Cut(c.call, " ")
		w := httptest.NewRecorder()
		play(c.part, back).ServeHTTP(w, httptest.NewRequest(method, address, strings.NewReader(c.body)))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.says) {
			t.Errorf("%s %.60s: got %d, want %d and %q: %.300s", c.call, c.body, w.Code, c.status, c.says, w.Body)
		}
		want := "application/json"
		if c.status >= 400 {
			want = "application/problem+json"
		} else if c.says == "<svg" {
			want = "image/svg+xml"
		}
		if got := w.Header().Get("Content-Type"); got != want {
			t.Errorf("%s: the answer is %s, not %s", c.call, got, want)
		}
	}
}

// This one needs a real network, although it is only the one inside this
// machine.
func TestTheLogSaysWhatIsWrongWithTheConnection(t *testing.T) {
	plain, secure, gone := httptest.NewServer(play("cart", sample.New())), httptest.NewTLSServer(nil), httptest.NewServer(nil)
	defer plain.Close()
	defer secure.Close()
	gone.Close()
	secure.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	for address, want := range map[string]string{
		plain.URL:  "",
		gone.URL:   "connection refused",
		secure.URL: "the certificate is not valid here",
		strings.Replace(plain.URL, "http:", "https:", 1): "http: server gave HTTP response to HTTPS client",
	} {
		at, err := url.Parse(address)
		must(t, err)
		s := sample.New()
		Use(s, map[string]*url.URL{"cart": at}, web.NewMetrics())
		if _, err = s.PricedCart(t.Context(), cart); want == "" {
			must(t, err)
			continue
		}
		p, _ := errors.AsType[*shop.Problem](err)
		if p == nil || p.Message != "The cart does not answer. Try again in a moment." || p.Cause.Error() != "cart: GET /carts/{id}: "+want {
			t.Errorf("got %v, %v, want %q", err, errors.Unwrap(err), want)
		}
	}

	unknown := &url.Error{Op: "Get", URL: "http://secret/", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "secret", Server: "10.0.0.1:53"}}}
	broken := &picture{body: io.NopCloser(iotest.ErrReader(unknown)), left: 1}
	if _, err := broken.Read(make([]byte, 1)); err.Error() != "the name cannot be looked up" {
		t.Errorf("got %q", err)
	}
}
