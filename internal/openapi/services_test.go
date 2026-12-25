package openapi_test

import (
	"bytes"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/junior/mushop-api/internal/config"
	"github.com/junior/mushop-api/internal/openapi"
	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/service"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

const services = "../../api/services.openapi.json"

func TestServicesHaveTheCallsOfTheFile(t *testing.T) {
	code := map[string]string{}
	for _, part := range config.Parts {
		for _, route := range service.Routes(part, sample.New()) {
			code[route.Pattern] = part
		}
	}
	if file := must(openapi.Open(services)); !maps.Equal(code, file.Tags) {
		t.Errorf("the code has %v\nand the file %v", code, file.Tags)
	}
}

// A service answers every part of this shop. What both sides send has to keep to
// the file, and in the end no answer is left in the file that never came.
func TestServicesAnswerAsTheFileSays(t *testing.T) {
	file, ctx := must(openapi.Open(services)), t.Context()
	inFrontOf := func(behind *shop.Shop) *shop.Shop {
		addresses := map[string]*url.URL{}
		for _, part := range config.Parts {
			mux := http.NewServeMux()
			web.Mount(mux, "/", service.Routes(part, behind))
			server := httptest.NewServer(checked(t, file, mux))
			t.Cleanup(server.Close)
			addresses[part] = must(url.Parse(server.URL))
		}
		return shopWith(addresses)
	}
	s := inFrontOf(sample.New())

	guest := must(s.Customers.SignIn(ctx, sample.Guest))
	mimi := shop.NewCustomer{Username: "mimi", Password: "purr", FirstName: "Mimi", LastName: "Miller"}
	coolcat := shop.NewCustomer{Username: "CoolCat", Password: "purr", FirstName: "Cool", LastName: "Cat"}
	powder := must(s.Product(ctx, "MU-111"))
	order := shop.NewOrder{
		Cart: "p_1", Customer: guest, Sums: shop.Sums{Subtotal: 14_50, Shipping: 4_99, Total: 19_49},
		Items: []shop.Item{{Product: powder, Quantity: 2, Total: 14_50}},
	}
	number := must(s.Orders.Place(ctx, order)).ID
	changed, refused := order, order
	changed.Items = []shop.Item{{Product: powder, Quantity: 1, Total: 7_25}}
	refused.Cart, refused.Customer.Card = "p_2", &shop.Card{LastFour: "0002", Expires: "12/30"}
	cart := shop.Cart{
		ID: "a_1", Lines: []shop.Line{{Product: "MU-111", Quantity: 2}}, From: []string{"a_2"},
		State: shop.Taken, By: "p_1", Order: number, Until: time.Now(),
	}
	steps := []struct {
		want shop.Kind
		call func() (any, error)
	}{
		{"", func() (any, error) {
			return s.Search(ctx, shop.Query{Words: "comb", Categories: []string{"Brushes", "Bowls"}, Min: 1, Max: new(shop.Cents(99_99)), Limit: 1, Cursor: "0"})
		}},
		{"", func() (any, error) { return s.Lookup(ctx, []string{"MU-111", "MU-112"}) }},
		{"", func() (any, error) { return picture(s.Image(ctx, "MU-111.svg")) }},
		{"", func() (any, error) { return s.Carts.Cart(ctx, "p_3") }},
		{"", func() (any, error) { return s.Carts.SaveCart(ctx, cart) }},
		{"", func() (any, error) { return s.Customers.Register(ctx, mimi) }},
		{"", func() (any, error) { return s.Customers.SignIn(ctx, sample.Guest) }},
		{"", func() (any, error) { return s.Customers.Customer(ctx, guest.ID) }},
		{"", func() (any, error) { return s.Customers.SetAddress(ctx, guest.ID, guest.Address) }},
		{"", func() (any, error) { return s.Customers.SetAddress(ctx, guest.ID, nil) }},
		{"", func() (any, error) { return s.Customers.SetCard(ctx, guest.ID, guest.Card) }},
		{"", func() (any, error) { return s.Customers.SetCard(ctx, guest.ID, nil) }},
		{"", func() (any, error) { return s.Orders.Place(ctx, order) }},
		{"", func() (any, error) { return s.Orders.Order(ctx, number) }},
		{"", func() (any, error) { return s.Orders.OrdersOf(ctx, guest.ID) }},

		{shop.Invalid, func() (any, error) { return s.Search(ctx, shop.Query{Cursor: "x"}) }},
		{shop.NotFound, func() (any, error) { return picture(s.Image(ctx, "x.svg")) }},
		{shop.Changed, func() (any, error) { return s.Carts.SaveCart(ctx, cart) }},
		{shop.Invalid, func() (any, error) {
			return s.Carts.SaveCart(ctx, shop.Cart{ID: "p_3", Lines: []shop.Line{{Product: "MU-111"}}})
		}},
		{shop.Invalid, func() (any, error) { return s.Customers.Register(ctx, shop.NewCustomer{}) }},
		{shop.NameTaken, func() (any, error) { return s.Customers.Register(ctx, coolcat) }},
		{shop.WrongLogin, func() (any, error) { return s.Customers.SignIn(ctx, shop.Login{}) }}, // whatever was typed
		{shop.SignedOut, func() (any, error) { return s.Customers.Customer(ctx, "x") }},
		{shop.SignedOut, func() (any, error) { return s.Customers.SetAddress(ctx, "x", guest.Address) }},
		{shop.SignedOut, func() (any, error) { return s.Customers.SetAddress(ctx, "x", nil) }},
		{shop.SignedOut, func() (any, error) { return s.Customers.SetCard(ctx, "x", guest.Card) }},
		{shop.SignedOut, func() (any, error) { return s.Customers.SetCard(ctx, "x", nil) }},
		{shop.Invalid, func() (any, error) { return s.Customers.SetAddress(ctx, guest.ID, &shop.Address{}) }},
		{shop.Invalid, func() (any, error) { return s.Customers.SetCard(ctx, guest.ID, &shop.Card{}) }},
		{shop.Invalid, func() (any, error) { return s.Orders.Place(ctx, shop.NewOrder{}) }},
		{shop.CartClosed, func() (any, error) { return s.Orders.Place(ctx, changed) }},
		{shop.CardRefused, func() (any, error) { return s.Orders.Place(ctx, refused) }},
		{shop.NotFound, func() (any, error) { return s.Orders.Order(ctx, "x") }},
	}
	for i, step := range steps {
		if _, err := step.call(); shop.KindOf(err) != step.want || step.want == "" && err != nil {
			t.Errorf("step %d: %v, but it should be %q", i, err, step.want)
		}
	}

	// The data of these services is in other services, and those are gone.
	nowhere := must(url.Parse("http://127.0.0.1:1"))
	s = inFrontOf(shopWith(map[string]*url.URL{"catalogue": nowhere, "cart": nowhere, "customer": nowhere, "order": nowhere}))
	for i, step := range steps {
		if _, err := step.call(); step.want == "" && shop.KindOf(err) != shop.Unavailable {
			t.Errorf("step %d: %v, although the service cannot reach its data", i, err)
		}
	}
	for name := range file.Unseen.Range {
		t.Errorf("the answer %v never came", name)
	}
}

func shopWith(services map[string]*url.URL) *shop.Shop {
	s := &shop.Shop{}
	service.Use(s, services, web.NewMetrics())
	return s
}

// checked compares what a service gets and what it answers with the file.
func checked(t *testing.T, file *openapi.File, service http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent := must(io.ReadAll(r.Body))
		r.Body = io.NopCloser(bytes.NewReader(sent))
		answer := httptest.NewRecorder()
		service.ServeHTTP(answer, r)
		got := answer.Result()
		got.Request = r
		if err := file.Check(got, sent, answer.Body.Bytes()); err != nil {
			t.Error(err)
		}
		maps.Copy(w.Header(), answer.Header())
		w.WriteHeader(answer.Code)
		w.Write(answer.Body.Bytes())
	})
}

func picture(i shop.Image, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return io.ReadAll(i.Body)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
