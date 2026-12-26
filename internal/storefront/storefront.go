// Package storefront is the door for the pages of the shop: everything under
// /api that the MuShop storefront calls. The form of the answers is the
// storefront's, not the shop's.
//
// Where there is something sensible to do, this door does it and does not
// refuse. More than 99 of a product are 99, for example.
package storefront

import (
	"encoding/json/v2"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// Door answers the storefront.
type Door struct {
	Shop     *shop.Shop
	Visitors *web.Visitors
	Address  web.Address
	Guest    *shop.Login // the sample customer, nil if a service knows the customers
	Chat     string      // who answers as the helper: "rules", "agent", or "" for nobody
}

// Routes returns every call of the storefront.
func (d *Door) Routes() []web.Route {
	return []web.Route{
		// The same for every visitor. They never set a cookie, so they can be kept.
		{Pattern: "GET /api/config", Handler: forAll(d.config)},
		{Pattern: "GET /api/catalogue", Handler: forAll(d.products)},
		{Pattern: "GET /api/catalogue/{id}", Handler: forAll(d.product)},
		{Pattern: "GET /api/catalogue/images/{file}", Handler: d.image},

		{Pattern: "GET /api/cart", Handler: d.cart},
		{Pattern: "POST /api/cart", Handler: d.addToCart},
		{Pattern: "DELETE /api/cart", Handler: d.emptyCart},
		{Pattern: "POST /api/cart/update", Handler: d.setQuantity},
		{Pattern: "DELETE /api/cart/{id}", Handler: d.removeFromCart},

		{Pattern: "POST /api/register", Handler: d.register},
		{Pattern: "POST /api/login", Handler: d.login},
		{Pattern: "GET /api/logout", Handler: d.logout},
		{Pattern: "POST /api/logout", Handler: d.logout},
		{Pattern: "POST /api/newsletter", Handler: d.newsletter},

		{Pattern: "GET /api/profile", Handler: d.signedIn(d.profile)},
		{Pattern: "GET /api/customers/{id}", Handler: d.signedIn(d.customer)},
		{Pattern: "GET /api/address", Handler: d.signedIn(d.address)},
		{Pattern: "POST /api/address", Handler: d.signedIn(d.setAddress)},
		{Pattern: "DELETE /api/addresses/{id}", Handler: d.signedIn(d.removeAddress)},
		{Pattern: "GET /api/card", Handler: d.signedIn(d.card)},
		{Pattern: "POST /api/card", Handler: d.signedIn(d.setCard)},
		{Pattern: "DELETE /api/cards/{id}", Handler: d.signedIn(d.removeCard)},
		{Pattern: "GET /api/orders", Handler: d.signedIn(d.orders)},
		{Pattern: "POST /api/orders", Handler: d.signedIn(d.placeOrder)},
		{Pattern: "GET /api/orders/{id}", Handler: d.signedIn(d.order)},
	}
}

// forAll wraps an answer that is the same for every visitor. A browser may keep it,
// but has to ask whether it is still true.
func forAll(get func(*http.Request) (any, error)) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		v, err := get(r)
		if err != nil {
			return err
		}
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		web.ForAll(w, r, "no-cache", data)
		return nil
	}
}

// config tells the pages who answers in the chat, and who can try the shop at once.
// Whether there is a chat goes by the address of the page, and not by who asks.
func (d *Door) config(r *http.Request) (any, error) {
	chat := d.Chat
	if chat != "" && !d.Address.KnownPage(r) {
		chat = "" // The helper would refuse every question of this page.
	}
	return struct {
		Chat  string      `json:"chat,omitempty"`
		Guest *shop.Login `json:"guest,omitempty"`
	}{chat, d.Guest}, nil
}

func (d *Door) products(r *http.Request) (any, error) {
	q := r.URL.Query()
	size, err := number(q.Get("size"), 0, 1000)
	if err != nil {
		return nil, err
	}
	page, err := number(q.Get("page"), 1, 1_000_000)
	if err != nil {
		return nil, err
	}
	var wanted shop.Query
	if names := q.Get("categories"); names != "" {
		wanted.Categories = strings.Split(names, ",")
	}
	found, err := d.Shop.Search(r.Context(), wanted)
	if err != nil {
		return nil, err
	}
	list := make([]product, 0, len(found.Products))
	for _, p := range found.Products {
		list = append(list, toProduct(p))
	}
	if size > 0 {
		from := min((page-1)*size, len(list))
		list = list[from:min(from+size, len(list))]
	}
	return list, nil
}

func (d *Door) product(r *http.Request) (any, error) {
	p, err := d.Shop.Product(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return toProduct(p), nil
}

func (d *Door) image(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("file")
	i, err := d.Shop.Image(r.Context(), name)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", shop.PictureType(name)) // never what a service says
	h.Set("Cache-Control", "public, max-age=300")
	// Opened alone, a drawing is a document, and this keeps it from running
	// anything.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	return web.Picture(w, i)
}

// cart returns what the visitor has picked. Somebody new gets a cart here,
// because every page asks for it before anything can be clicked. So two quick
// clicks go into the same cart.
func (d *Door) cart(w http.ResponseWriter, r *http.Request) error {
	who := d.Visitors.Read(r)
	if who.Cart == "" {
		who.Cart = shop.NewCartID()
		d.Visitors.Write(w, who)
		return web.JSON(w, http.StatusOK, toLines(nil))
	}
	b, err := d.Shop.PricedCart(r.Context(), who.Cart)
	if err != nil {
		return err
	}
	if b.State != shop.Open {
		b.Items = nil // it is an order now
	}
	return web.JSON(w, http.StatusOK, toLines(b.Items))
}

// change lets f change the cart of the visitor. If that cart was already
// ordered, or if there is none, the visitor gets a new one.
func (d *Door) change(w http.ResponseWriter, r *http.Request, f func(cart string) error) error {
	who := d.Visitors.Read(r)
	if who.Cart != "" {
		if err := f(who.Cart); shop.KindOf(err) != shop.CartClosed {
			return err
		}
	}
	who.Cart = shop.NewCartID()
	if err := f(who.Cart); err != nil {
		return err
	}
	d.Visitors.Write(w, who)
	return nil
}

type item struct {
	ID       string `json:"id"`
	Quantity *int   `json:"quantity"`
}

func (d *Door) addToCart(w http.ResponseWriter, r *http.Request) error {
	in := item{Quantity: new(1)}
	if err := web.Read(r, &in); err != nil {
		return err
	}
	if in.ID == "" || in.Quantity == nil {
		return &shop.Problem{Kind: shop.Invalid, Message: "Send the id of a product."}
	}
	if err := d.change(w, r, func(cart string) error {
		return d.Shop.AddToCart(r.Context(), cart, in.ID, min(*in.Quantity, shop.MaxQuantity))
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusCreated)
	return nil
}

func (d *Door) setQuantity(w http.ResponseWriter, r *http.Request) error {
	var in item
	if err := web.Read(r, &in); err != nil {
		return err
	}
	if in.ID == "" || in.Quantity == nil {
		return &shop.Problem{Kind: shop.Invalid, Message: "Send the id of a product and how many of it."}
	}
	return d.change(w, r, func(cart string) error {
		return d.Shop.SetQuantity(r.Context(), cart, in.ID, min(*in.Quantity, shop.MaxQuantity))
	})
}

func (d *Door) removeFromCart(w http.ResponseWriter, r *http.Request) error {
	return d.change(w, r, func(cart string) error { return d.Shop.SetQuantity(r.Context(), cart, r.PathValue("id"), 0) })
}

func (d *Door) emptyCart(w http.ResponseWriter, r *http.Request) error {
	return d.change(w, r, func(cart string) error { return d.Shop.EmptyCart(r.Context(), cart) })
}

func (d *Door) register(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		FirstName string `json:"firstName"`
		LastName  string `json:"lastName"`
		Email     string `json:"email"`
	}
	if err := web.Read(r, &in); err != nil {
		return err
	}
	c, err := d.Shop.Register(r.Context(), shop.NewCustomer(in))
	if err != nil {
		return err
	}
	d.signIn(w, r, c)
	return web.JSON(w, http.StatusCreated, toUser(c))
}

func (d *Door) login(w http.ResponseWriter, r *http.Request) error {
	name, password, ok := r.BasicAuth()
	if !ok {
		return &shop.Problem{Kind: shop.WrongLogin, Message: "Enter your user name and password."}
	}
	c, err := d.Shop.Customers.SignIn(r.Context(), shop.Login{Username: utf8Text(name), Password: utf8Text(password)})
	if err != nil {
		return err
	}
	d.signIn(w, r, c)
	return web.JSON(w, http.StatusOK, toUser(c))
}

// signIn keeps the cart that the visitor has filled before.
func (d *Door) signIn(w http.ResponseWriter, r *http.Request, c shop.Customer) {
	d.Visitors.Write(w, d.Visitors.Read(r).SignIn(c.ID))
}

// logout also answers GET, because the storefront uses it. A link on another
// site must not sign anybody out.
func (d *Door) logout(w http.ResponseWriter, r *http.Request) error {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return &shop.Problem{Kind: shop.Invalid, Message: "Sign out in the shop itself."}
	}
	d.Visitors.Forget(w)
	return nil
}

func (d *Door) newsletter(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Email string `json:"email"`
	}
	if err := web.Read(r, &in); err != nil {
		return err
	}
	if err := d.Shop.Subscribe(in.Email); err != nil {
		return err
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

// signedIn calls f with the visitor if they are a customer.
func (d *Door) signedIn(f func(w http.ResponseWriter, r *http.Request, who web.Visitor) error) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		who := d.Visitors.Read(r)
		if who.Customer == "" {
			return &shop.Problem{Kind: shop.SignedOut, Message: "Sign in first."}
		}
		return f(w, r, who)
	}
}

func (d *Door) profile(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	c, err := d.Shop.Customers.Customer(r.Context(), who.Customer)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, toUser(c))
}

func (d *Door) customer(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	if r.PathValue("id") != who.Customer {
		return &shop.Problem{Kind: shop.NotFound, Message: "There is no such customer."}
	}
	return d.profile(w, r, who)
}

func (d *Door) address(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	c, err := d.Shop.Customers.Customer(r.Context(), who.Customer)
	switch {
	case err != nil:
		return err
	case c.Address == nil:
		return &shop.Problem{Kind: shop.NotFound, Message: "There is no address yet."}
	}
	return web.JSON(w, http.StatusOK, toAddress(*c.Address))
}

func (d *Door) setAddress(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	var in struct {
		Number   text `json:"number"`
		Street   text `json:"street"`
		City     text `json:"city"`
		Postcode text `json:"postcode"`
		Country  text `json:"country"`
	}
	if err := web.Read(r, &in); err != nil {
		return err
	}
	a := shop.Address{Number: string(in.Number), Street: string(in.Street), City: string(in.City), Postcode: string(in.Postcode), Country: string(in.Country)}
	c, err := d.Shop.SetAddress(r.Context(), who.Customer, a)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, toAddress(*c.Address))
}

// removeAddress is no error if there is none, because nothing is left to do.
func (d *Door) removeAddress(_ http.ResponseWriter, r *http.Request, who web.Visitor) error {
	_, err := d.Shop.Customers.SetAddress(r.Context(), who.Customer, nil)
	return err
}

func (d *Door) card(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	c, err := d.Shop.Customers.Customer(r.Context(), who.Customer)
	switch {
	case err != nil:
		return err
	case c.Card == nil:
		return &shop.Problem{Kind: shop.NotFound, Message: "There is no card yet."}
	}
	return web.JSON(w, http.StatusOK, toCard(*c.Card))
}

// setCard keeps the last four digits. The rest of the number and the security
// code are forgotten here.
func (d *Door) setCard(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	var in struct {
		Number  text `json:"longNum"`
		Expires text `json:"expires"`
	}
	if err := web.Read(r, &in); err != nil {
		return err
	}
	c, err := d.Shop.SetCard(r.Context(), who.Customer, string(in.Number), string(in.Expires))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, toCard(*c.Card))
}

func (d *Door) removeCard(_ http.ResponseWriter, r *http.Request, who web.Visitor) error {
	_, err := d.Shop.Customers.SetCard(r.Context(), who.Customer, nil)
	return err
}

func (d *Door) orders(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	list, err := d.Shop.OrdersOf(r.Context(), who.Customer)
	if err != nil {
		return err
	}
	out := make([]order, 0, len(list))
	for _, o := range list {
		out = append(out, toOrder(o))
	}
	return web.JSON(w, http.StatusOK, out)
}

func (d *Door) order(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	o, err := d.Shop.Order(r.Context(), who.Customer, r.PathValue("id"))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, toOrder(o))
}

// placeOrder gives the visitor a new cart, because the old one is an order now.
func (d *Door) placeOrder(w http.ResponseWriter, r *http.Request, who web.Visitor) error {
	o, err := d.Shop.PlaceOrder(r.Context(), who.Customer, who.Cart)
	if err == nil || shop.KindOf(err) == shop.CartClosed {
		who.Cart = shop.NewCartID()
		d.Visitors.Write(w, who)
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, toOrder(o))
}

func number(s string, fallback, most int) (int, error) {
	if s == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > most {
		return 0, &shop.Problem{Kind: shop.Invalid, Message: "Choose a number from 1 to " + strconv.Itoa(most) + "."}
	}
	return n, nil
}

// utf8Text reads what a browser put into the header for signing in. Older code
// writes one byte for each letter there.
func utf8Text(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	letters := make([]rune, len(s))
	for i := range len(s) {
		letters[i] = rune(s[i])
	}
	return string(letters)
}
