package page

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	m.Run()
}

// catalogue stands in for the part that knows the products.
type catalogue struct {
	shop.Catalogue
	products []shop.Product
	problem  error
}

func (c *catalogue) Lookup(context.Context, []string) ([]shop.Product, error) {
	return slices.Clone(c.products), c.problem
}

// newShop returns a shop with five products and its pages.
func newShop() (*Pages, *catalogue) {
	goods := &catalogue{products: []shop.Product{
		{ID: "brush", Title: "Brush", Price: 9_40, Stock: 60, Images: []string{"brush.svg"}},
		{ID: "bowl", Title: "Bowl", Price: 8_75, Stock: 22},
		{ID: "comb", Title: "Comb", Price: 14_80, Stock: 2},
		{ID: "leaflet", Title: "Leaflet", Stock: 9},
		{ID: "mat", Title: `<b onclick="alert(1)">Mat</b> & "more"`, Price: 7_90, Images: []string{`"><script>.svg`}},
	}}
	s := sample.New()
	s.Catalogue = goods
	return &Pages{Shop: s, Visitors: web.NewVisitors([]byte("a secret for the tests"), false), Guest: &sample.Guest, Storefront: true, Chat: "rules"}, goods
}

// newList fills a list like an agent does, and returns the address of its page.
func newList(t *testing.T, p *Pages, lines ...shop.Line) string {
	t.Helper()
	b, err := p.Shop.FillAgentCart(t.Context(), "", lines)
	if err != nil {
		t.Fatal(err)
	}
	return "/api/checkout/" + b.ID
}

// person is somebody with a browser. It keeps the cookie, and it presses only
// buttons that are on the page.
type person struct {
	*httptest.ResponseRecorder // the page
	t                          *testing.T
	pages                      *Pages
	path, cookie               string
}

func visit(t *testing.T, p *Pages, path string) *person {
	t.Helper()
	who := &person{t: t, pages: p}
	who.open(path)
	return who
}

func (p *person) open(path string) {
	p.t.Helper()
	p.send("GET", path, nil)
	if p.Header().Get("Set-Cookie") != "" {
		p.t.Error("somebody who only looks got a cookie")
	}
}

func (p *person) press(button string) {
	p.t.Helper()
	b := regexp.MustCompile(`<button class="[^"]*"(?: name="(\w+)" value="(\w+)")?>` + button + `</button>`).FindStringSubmatch(p.Body.String())
	version := regexp.MustCompile(`name="version" value="(\w+)"`).FindStringSubmatch(p.Body.String())
	if b == nil || version == nil {
		p.t.Fatalf("there is no button %q on the page: %s", button, p.text())
	}
	p.send("POST", p.path, url.Values{"version": {version[1]}, b[1]: {b[2]}})
}

func (p *person) send(method, path string, form url.Values) {
	p.t.Helper()
	r := httptest.NewRequestWithContext(p.t.Context(), method, "http://localhost:8080"+path, strings.NewReader(form.Encode()))
	r.Header.Set("Accept", "text/html,*/*;q=0.8")
	r.Header.Set("Cookie", p.cookie)
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://localhost:8080")
	}
	p.path, p.ResponseRecorder = path, answer(p.pages, r)
	for _, c := range p.Result().Cookies() {
		p.cookie = c.Name + "=" + c.Value
	}
	if p.Code != http.StatusSeeOther {
		p.checkPage()
	}
}

// answer sends a request through everything that is in front of the pages.
func answer(p *Pages, r *http.Request) *httptest.ResponseRecorder {
	mux, w := http.NewServeMux(), httptest.NewRecorder()
	web.Mount(mux, "/api/", p.Routes())
	web.Own(web.SameSite(nil, mux)).ServeHTTP(w, r)
	return w
}

var (
	styles   = regexp.MustCompile(`(?s)<style>(.*?)</style>`)
	scripts  = regexp.MustCompile(`(?s)<script type="module">(.*?)</script>`)
	tags     = regexp.MustCompile(`<[^>]*>`)
	unsafe   = regexp.MustCompile(`(?i)<script|<style|\s(style|on\w+)=`)
	targets  = regexp.MustCompile(`(?:href|src)="([^"]*)"`)
	onButton = regexp.MustCompile(`class="button[^>]*>([^<]*)<`)
)

// checkPage checks what is true for every page that a person can get.
func (p *person) checkPage() {
	p.t.Helper()
	page, policy := p.Body.String(), p.Header().Values("Content-Security-Policy")
	style, script := styles.FindStringSubmatch(page), scripts.FindStringSubmatch(page)
	if len(policy) != 1 || style == nil || !strings.Contains(policy[0], "; style-src "+hash(style[1])+";") {
		p.t.Errorf("the policy does not allow the style of the page: %q", policy)
	}
	if script != nil && !strings.Contains(policy[0], "; script-src "+hash(script[1])+";") {
		p.t.Errorf("the policy does not allow the script of the page: %q", policy)
	}
	rest := styles.ReplaceAllString(scripts.ReplaceAllString(page, ""), "")
	if found := unsafe.FindString(strings.Join(tags.FindAllString(rest, -1), "")); found != "" {
		p.t.Errorf("the policy does not cover %q", found)
	}
	for _, target := range targets.FindAllStringSubmatch(rest, -1) {
		if !strings.HasPrefix(target[1], "/") || strings.HasPrefix(target[1], "//") {
			p.t.Errorf("the page leads to another place: %s", target[1])
		}
		if !p.pages.Storefront && strings.HasSuffix(target[1], ".html") {
			p.t.Errorf("the page leads to %s, but there is no storefront", target[1])
		}
	}
	for name, want := range map[string]string{"Referrer-Policy": "strict-origin", "Cache-Control": "no-store", "X-Robots-Tag": "noindex", "Content-Type": "text/html; charset=utf-8"} {
		if got := p.Header().Values(name); !slices.Equal(got, []string{want}) {
			p.t.Errorf("%s is %q", name, got)
		}
	}
	p.sees("This is a demo shop. Nothing is paid and nothing is sent.")
}

// text returns what a person reads.
func (p *person) text() string {
	page := styles.ReplaceAllString(scripts.ReplaceAllString(p.Body.String(), ""), "")
	return strings.Join(strings.Fields(html.UnescapeString(tags.ReplaceAllString(page, " "))), " ")
}

func (p *person) sees(sentences ...string) {
	p.t.Helper()
	for _, s := range sentences {
		if !strings.Contains(p.text(), s) {
			p.t.Errorf("the page does not say %q, but: %s", s, p.text())
		}
	}
}

// visitor returns what the cookie says.
func (p *person) visitor() web.Visitor {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Cookie", p.cookie)
	return p.pages.Visitors.Read(r)
}

func (p *person) inCart() []shop.Line {
	c, err := p.pages.Shop.Carts.Cart(p.t.Context(), p.visitor().Cart)
	if err != nil {
		p.t.Fatal(err)
	}
	return c.Lines
}

func (p *person) order() {
	p.t.Helper()
	who := p.visitor()
	if _, err := p.pages.Shop.PlaceOrder(p.t.Context(), who.Customer, who.Cart); err != nil {
		p.t.Fatal(err)
	}
}

func (p *person) wentTo(address string) {
	p.t.Helper()
	if p.Code != http.StatusSeeOther || p.Header().Get("Location") != address {
		p.t.Fatalf("status %d, on to %q, not to %s", p.Code, p.Header().Get("Location"), address)
	}
}

const (
	take      = "Put this into my cart"
	takeRest  = "Put the rest into my cart"
	takeGuest = "Take this and use the sample customer"
)

func TestEveryStateOfAListHasASentenceAndAWayOn(t *testing.T) {
	brush, mat := shop.Line{Product: "brush", Quantity: 1}, shop.Line{Product: "mat", Quantity: 1}
	for name, c := range map[string]struct {
		lines   []shop.Line
		before  func(p *Pages, goods *catalogue, list string) // what happens before the person looks
		status  int
		text    string
		buttons []string
	}{
		"open": {[]shop.Line{brush}, nil, 200, "This was picked for you", []string{take, takeGuest}},
		"taken in another browser": {[]shop.Line{brush}, func(p *Pages, _ *catalogue, list string) {
			visit(t, p, list).press(take)
		}, 200, "This was picked for you", []string{take, takeGuest}},
		"sold out in part": {[]shop.Line{brush, mat}, nil, 200, "sold out", []string{takeRest, takeGuest}},
		"sold out":         {[]shop.Line{mat}, nil, 200, "Everything on this list is sold out Go back to where you got the link, and ask for something else.", []string{"To the shop"}},
		"empty":            {nil, nil, 200, "There is nothing on this list Go back to where you got the link, and ask for something.", []string{"To the shop"}},
		"ordered": {[]shop.Line{brush}, func(p *Pages, _ *catalogue, list string) {
			other := visit(t, p, list)
			other.press(takeGuest)
			other.order()
		}, 200, "This list was ordered The helper or assistant that made it can see that now.", []string{"To the shop"}},
		"canceled": {[]shop.Line{brush}, func(p *Pages, _ *catalogue, list string) {
			p.Shop.CancelAgentCart(t.Context(), strings.TrimPrefix(list, "/api/checkout/"))
		}, 200, "This list has ended Your cart and your orders stay as they are.", []string{"To the shop"}},
		"forgotten by a restart": {[]shop.Line{brush}, func(p *Pages, _ *catalogue, _ string) {
			p.Shop.Carts = sample.NewCarts()
		}, 404, "This link has ended", []string{"To the shop"}},
		"without an answer": {[]shop.Line{brush}, func(_ *Pages, goods *catalogue, _ string) {
			goods.problem = &shop.Problem{Kind: shop.Unavailable, Message: "http://10.0.0.7 is down"}
		}, 503, "The shop cannot look this up at the moment Wait a moment, then try again.", []string{"Try again"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, goods := newShop()
			list := newList(t, p, c.lines...)
			if c.before != nil {
				c.before(p, goods, list)
			}
			who := visit(t, p, list)
			who.sees(c.text)
			var buttons []string
			for _, b := range onButton.FindAllStringSubmatch(who.Body.String(), -1) {
				buttons = append(buttons, b[1])
			}
			if who.Code != c.status || !slices.Equal(buttons, c.buttons) {
				t.Errorf("status %d and the buttons %q", who.Code, buttons)
			}
			if c.status == 503 && (who.Header().Get("Retry-After") == "" || !strings.Contains(who.Body.String(), `href="`+list+`"`)) {
				t.Error("nothing says when and where to try again")
			}
		})
	}
}

func TestAListIsInTheCartOfEveryBrowserThatTookIt(t *testing.T) {
	p, _ := newShop()
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	first := visit(t, p, list)
	first.press(take)
	visit(t, p, list).press(take)
	first.open(list)
	first.sees("This is in your cart")
}

func TestALinkEndsAfterADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := newShop()
		list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
		time.Sleep(23 * time.Hour)
		visit(t, p, list).sees("This was picked for you")
		time.Sleep(2 * time.Hour)
		if who := visit(t, p, list); who.Code != 404 {
			t.Errorf("status %d", who.Code)
		}
	})
}

func TestLookingChangesNothing(t *testing.T) {
	p, _ := newShop()
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	owner := visit(t, p, newList(t, p, shop.Line{Product: "bowl", Quantity: 1}))
	owner.press(take)
	carts := func() (all []shop.Cart) {
		for _, id := range []string{strings.TrimPrefix(list, "/api/checkout/"), owner.visitor().Cart} {
			c, err := p.Shop.Carts.Cart(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, c)
		}
		return all
	}
	before := carts()
	for range 3 {
		visit(t, p, list) // a chat program that makes a preview of the link
		owner.open(list)
		owner.open("/api/")
	}
	if after := carts(); !reflect.DeepEqual(before, after) {
		t.Errorf("before: %+v\nafter:  %+v", before, after)
	}
}

func TestTheButtonPutsTheListIntoTheCart(t *testing.T) {
	p, _ := newShop()
	lines := []shop.Line{{Product: "brush", Quantity: 1}, {Product: "bowl", Quantity: 2}}
	list := newList(t, p, lines...)
	who := visit(t, p, list)
	page := who.ResponseRecorder
	who.press(take)
	who.wentTo("/cart.html")

	// The second half of a double click sends the same page again.
	who.ResponseRecorder = page
	who.press(take)
	who.wentTo("/cart.html")
	if got := who.inCart(); !slices.Equal(got, lines) {
		t.Errorf("in the cart: %v", got)
	}
	who.open(list)
	who.sees("This is in your cart", "To the cart")
}

func TestAClickBeforeTheFirstAnswerDoublesNothing(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "brush", Quantity: 1}))
	page := who.ResponseRecorder
	who.press(take)
	who.ResponseRecorder, who.cookie = page, "" // the browser has dropped the first answer, with its cookie
	who.press(take)
	who.sees("This page was out of date. Look at the list again.")
	who.press(take)
	who.wentTo("/cart.html")
	if got := who.inCart(); !slices.Equal(got, []shop.Line{{Product: "brush", Quantity: 1}}) {
		t.Errorf("in the cart: %v", got)
	}
}

func TestAPersonGetsOnlyWhatTheyHaveSeen(t *testing.T) {
	p, _ := newShop()
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	who := visit(t, p, list)
	if _, err := p.Shop.FillAgentCart(t.Context(), strings.TrimPrefix(list, "/api/checkout/"), []shop.Line{{Product: "bowl", Quantity: 3}}); err != nil {
		t.Fatal(err)
	}
	who.press(take)
	if who.Code != http.StatusConflict || who.cookie != "" {
		t.Errorf("status %d, cookie %q", who.Code, who.cookie)
	}
	who.sees("This page was out of date. Look at the list again.", "Bowl 3 x $8.75")
	who.press(take)
	who.wentTo("/cart.html")
	if got := who.inCart(); !slices.Equal(got, []shop.Line{{Product: "bowl", Quantity: 3}}) {
		t.Errorf("in the cart: %v", got)
	}
}

func TestACartThatWasOrderedIsNotUsedAgain(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "brush", Quantity: 1}))
	who.press(takeGuest)
	who.order()
	before := who.visitor()
	who.open(newList(t, p, shop.Line{Product: "bowl", Quantity: 1}))
	who.sees("Products $8.75 Shipping $4.99 Total $13.74")
	who.press(take)
	who.wentTo("/cart.html")
	if after := who.visitor(); after.Cart == before.Cart || after.Customer != before.Customer {
		t.Errorf("the cookie was %+v and is %+v", before, after)
	}
	if got := who.inCart(); !slices.Equal(got, []shop.Line{{Product: "bowl", Quantity: 1}}) {
		t.Errorf("in the cart: %v", got)
	}
}

func TestTheSampleCustomerCanOrderAtOnce(t *testing.T) {
	p, _ := newShop()
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	who := visit(t, p, list)
	who.press(takeGuest)
	who.wentTo("/checkout.html")
	who.order()
	who.open(list)
	who.sees("This list was ordered")
}

func TestSomebodyWhoIsSignedInStaysWhoTheyAre(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "brush", Quantity: 1}))
	who.press(takeGuest)
	customer := who.visitor().Customer

	who.open(newList(t, p, shop.Line{Product: "bowl", Quantity: 1}))
	if strings.Contains(who.Body.String(), takeGuest) {
		t.Error("the page offers the sample customer to somebody who is signed in")
	}
	// A page that was open in another tab still has the button.
	version := regexp.MustCompile(`name="version" value="(\w+)"`).FindStringSubmatch(who.Body.String())[1]
	who.send("POST", who.path, url.Values{"version": {version}, "as": {"guest"}})
	who.wentTo("/cart.html")
	if got := who.visitor().Customer; got != customer {
		t.Errorf("customer %s became %s", customer, got)
	}
}

func TestThePageSaysWhatWillBeInTheCart(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "bowl", Quantity: 1}))
	who.press(take)
	who.open(newList(t, p, shop.Line{Product: "mat", Quantity: 1}, shop.Line{Product: "comb", Quantity: 5}, shop.Line{Product: "leaflet", Quantity: 1}))
	who.sees(`Comb 2 x $14.80 only 2 left $29.60 Leaflet 1 x $0.00 $0.00 <b onclick="alert(1)">Mat</b> & "more" 1 x $7.90 sold out ` +
		"Already in your cart 1 x Bowl $8.75 This adds $29.60 Shipping $4.99 Together $43.34")
	who.press(takeRest)
	b, err := p.Shop.PricedCart(t.Context(), who.visitor().Cart)
	want := []shop.Line{{Product: "bowl", Quantity: 1}, {Product: "comb", Quantity: 2}, {Product: "leaflet", Quantity: 1}}
	if err != nil || !slices.Equal(b.Lines, want) || b.Sums.Total != 43_34 {
		t.Errorf("%+v, %v", b, err)
	}
}

func TestAListIsInTheCartOnlyIfAllOfItIs(t *testing.T) {
	p, _ := newShop()
	brush := shop.Line{Product: "brush", Quantity: 1}
	list := newList(t, p, brush)
	who := visit(t, p, list)
	who.press(take)
	inCart := func(quantity int) {
		if err := p.Shop.SetQuantity(t.Context(), who.visitor().Cart, "brush", quantity); err != nil {
			t.Fatal(err)
		}
	}
	inCart(0)
	who.open(list)
	who.press(take) // what was taken out comes back
	who.open(list)
	who.sees("This is in your cart")

	// The cart can hold no more of it. But only a list that was taken can tell its
	// assistant that it was ordered.
	inCart(shop.MaxQuantity)
	list = newList(t, p, brush)
	who.open(list)
	who.press(take)
	who.open(list)
	who.sees("This is in your cart")
}

func TestAFullCartIsNotTheEndOfTheList(t *testing.T) {
	p, goods := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "bowl", Quantity: 1}))
	who.press(take)
	for i := range shop.MaxLines - 1 {
		goods.products = append(goods.products, shop.Product{ID: "toy-" + string(rune('A'+i%26)) + string(rune('a'+i/26)), Title: "Toy", Price: 1_00, Stock: 1})
		if err := p.Shop.AddToCart(t.Context(), who.visitor().Cart, goods.products[len(goods.products)-1].ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	who.open(newList(t, p, shop.Line{Product: "brush", Quantity: 1}))
	who.sees("Your cart is full", "Take something out, then open this link again.", "To the cart")
}

func TestAFailureHalfwayCanBeRepeated(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, newList(t, p, shop.Line{Product: "brush", Quantity: 1}))
	carts := p.Shop.Carts
	p.Shop.Carts = listsOnly{carts}
	who.press(take)
	if who.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", who.Code)
	}
	who.sees("That did not work. Try again.")
	p.Shop.Carts = carts
	who.press(take)
	who.wentTo("/cart.html")
}

// listsOnly is a service that fails after the list was marked as taken and
// before the person's own cart is saved.
type listsOnly struct{ shop.Carts }

func (s listsOnly) SaveCart(ctx context.Context, c shop.Cart) (shop.Cart, error) {
	if c.From != nil {
		return shop.Cart{}, &shop.Problem{Kind: shop.Unavailable, Message: "The cart does not answer."}
	}
	return s.Carts.SaveCart(ctx, c)
}

func TestWithoutAStorefrontTheButtonStillWorks(t *testing.T) {
	p, _ := newShop()
	p.Storefront = false
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	who := visit(t, p, list)
	if strings.Contains(who.Body.String(), takeGuest) {
		t.Error("the page offers an order, but there is no page for it")
	}
	who.press(take)
	who.wentTo(list)
	who.open(list)
	who.sees("This is in your cart The pages of the shop are not running, so you cannot order yet.", "How to start them")
	who.open("/api/")
	who.sees("the storefront, and it is not connected", "MUSHOP_STOREFRONT")
}

func TestTheStartPage(t *testing.T) {
	p, _ := newShop()
	who := visit(t, p, "/api/")
	who.sees("Do not use a real password, card or address.", "Open the shop", "coolcat", "It is no AI, only a few rules,",
		"claude mcp add --transport http mushop http://localhost:8080/api/ucp/mcp", "three days", "order payment and delivery sample")
	if found := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval`).FindString(script); found != "" {
		t.Errorf("the script uses %s", found)
	}
	p.Guest, p.Chat, p.Address.Set = nil, "agent", &url.URL{Scheme: "https", Host: "mushop.example.com"}
	who.open("/api/")
	who.sees("An AI agent answers here, and it can be wrong.", "https://mushop.example.com/api/ucp/mcp")
	if strings.Contains(who.text(), "coolcat") {
		t.Error("the page names a sample customer, but there is none")
	}
}

func TestTheStartPageHasAHelperOnlyWhereItAnswers(t *testing.T) {
	var log strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	p, _ := newShop()
	for _, c := range []struct {
		chat, host string
		want       bool
	}{{"rules", "localhost:8080", true}, {"", "localhost:8080", false}, {"rules", "192.168.1.5:8080", false}} {
		p.Chat = c.chat
		r := httptest.NewRequest("GET", "http://"+c.host+"/api/", nil)
		r.Header.Set("Accept", "text/html")
		body := answer(p, r).Body.String()
		for _, part := range []string{"Ask the shop's helper", "<script"} {
			if strings.Contains(body, part) != c.want {
				t.Errorf("with %q at %s the page has %s: %t", c.chat, c.host, part, !c.want)
			}
		}
	}
	if got := log.String(); strings.Count(got, "has no chat") != 1 || !strings.Contains(got, "page=http://192.168.1.5:8080") {
		t.Errorf("the log says %q", got)
	}
}

func TestCurlGetsText(t *testing.T) {
	p, _ := newShop()
	r := httptest.NewRequest("GET", "http://localhost:8080/api/", nil)
	r.Header.Set("Accept", "*/*")
	w := answer(p, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || strings.Contains(w.Body.String(), "<") {
		t.Errorf("%d %v\n%s", w.Code, w.Header(), w.Body)
	}
	for _, want := range []string{"http://localhost:8080/\n", "http://localhost:8080/api/ucp/mcp\n", "coolcat", "order      sample\n", "Do not use a real password", "three days"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("%q is missing in:\n%s", want, w.Body)
		}
	}
}

// deaf is a service that takes every question and never answers.
type deaf struct {
	shop.Customers
	asked atomic.Int32
	end   chan struct{}
}

func (d *deaf) Customer(context.Context, string) (shop.Customer, error) {
	d.asked.Add(1)
	<-d.end // it does not even notice that the caller has given up
	return shop.Customer{}, nil
}

// closed is a service that cannot be reached.
type closed struct{ shop.Orders }

func (closed) Order(context.Context, string) (shop.Order, error) {
	return shop.Order{}, &shop.Problem{Kind: shop.Unavailable, Message: "http://10.0.0.7 is down", Cause: errors.New("dial 10.0.0.7")}
}

func TestTheStartPageShowsWhichServicesAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _ := newShop()
		customers := &deaf{end: make(chan struct{})}
		defer close(customers.end)
		p.Shop.Customers, p.Shop.Orders = customers, closed{}
		p.Services = []string{"customer", "cart", "order"}

		start := time.Now()
		who := visit(t, p, "/api/")
		if took := time.Since(start); took != time.Second {
			t.Errorf("the page took %v", took)
		}
		who.sees("catalogue products and pictures sample", "cart carts and lists service, answers",
			"customer sign-in, address and card service, does not answer", "order payment and delivery service, does not answer")

		// The answers count for two seconds.
		who.open("/api/")
		time.Sleep(time.Second)
		who.open("/api/")
		if n := customers.asked.Load(); n != 1 {
			t.Errorf("the service was asked %d times", n)
		}
		time.Sleep(time.Second)
		p.Shop.Orders = sample.NewOrders()

		// They come from a visitor who has already left, and are right all the same.
		gone, leave := context.WithCancel(t.Context())
		leave()
		answer(p, httptest.NewRequestWithContext(gone, "GET", "http://localhost:8080/api/", nil))
		who.open("/api/")
		who.sees("order payment and delivery service, answers")
	})
}

func TestNoPageShowsWhereAServiceIs(t *testing.T) {
	p, goods := newShop()
	list := newList(t, p, shop.Line{Product: "brush", Quantity: 1})
	goods.problem = &shop.Problem{Kind: shop.Unavailable, Message: "http://10.0.0.7 is down", Cause: errors.New("dial 10.0.0.7")}
	p.Shop.Orders, p.Services = closed{}, []string{"catalogue", "order"}
	pages := visit(t, p, list).Body.String() + visit(t, p, "/api/").Body.String() +
		answer(p, httptest.NewRequest("GET", "http://localhost:8080/api/", nil)).Body.String()
	if strings.Contains(pages, "10.0.0.7") {
		t.Errorf("an address is on a page:\n%s", pages)
	}
}
