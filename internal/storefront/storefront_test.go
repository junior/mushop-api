package storefront_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/config"
	"github.com/junior/mushop-api/internal/openapi"
	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/service"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/storefront"
	"github.com/junior/mushop-api/internal/web"
)

// Calls with something in them, as the pages send them.
const (
	powder = `POST /api/cart {"id":"MU-111"}`
	mimi   = `POST /api/register {"username":"mimi","password":"purr","firstName":"Mimi","lastName":"Miller","email":"mimi@example.com"}`
	lane   = `POST /api/address {"number":9,"street":"Lives Lane","city":"Purrville","postcode":12345,"country":"USA"}`
	card   = `POST /api/card {"longNum":"1234 5678 9012 3456","expires":"12/30","ccv":"never read"}`
)

var address = &url.URL{Scheme: "http", Host: "shop.test"}

// browser is the browser of a visitor. All of them in one test are in the same
// shop.
type browser struct {
	*testing.T
	*shop.Shop
	http.Client
	file *openapi.File
}

// open puts a shop with sample data together, as main.go does, and lets a first
// visitor in.
func open(t *testing.T) *browser {
	file, err := openapi.Open("../../api/storefront.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	s, mux := sample.New(), http.NewServeMux()
	door := &storefront.Door{Shop: s, Visitors: web.NewVisitors([]byte("secret"), false), Address: web.Address{Set: address}, Guest: &sample.Guest, Chat: "agent"}
	web.Mount(mux, "/api/", door.Routes())
	server := httptest.NewTestServer(t, web.Observed(web.NewMetrics(), web.Own(web.SameSite(nil, mux))))
	return (&browser{T: t, Shop: s, Client: *server.Client(), file: file}).stranger()
}

// stranger returns a browser without cookies.
func (b *browser) stranger() *browser {
	other := *b
	other.Jar, _ = cookiejar.New(nil)
	return &other
}

// twin returns a browser with the same cookies.
func (b *browser) twin() *browser {
	other := b.stranger()
	other.Jar.SetCookies(address, b.Jar.Cookies(address))
	return other
}

type answer struct {
	http.Header
	text string
}

// id returns the id of a customer or an order, which is their first field.
func (a answer) id() string { return strings.Split(a.text, `"`)[3] }

// do sends a call, which is a method, a path and maybe a body, and compares the
// answer with the file. If want is not 0, it has to be the status.
func (b *browser) do(want int, call string, header ...string) answer {
	b.Helper()
	part := append(strings.SplitN(call, " ", 3), "")
	r, _ := http.NewRequest(part[0], address.String()+part[1], strings.NewReader(part[2]))
	if part[2] != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if part[1] == "/api/login" {
		r.SetBasicAuth(sample.Guest.Username, sample.Guest.Password)
	}
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	got, err := b.Do(r)
	if err != nil {
		b.Error(err)
		return answer{}
	}
	defer got.Body.Close()
	text, err := io.ReadAll(got.Body)
	if err := errors.Join(err, b.file.Check(got, []byte(part[2]), text)); err != nil {
		b.Error(err)
	}
	if want != 0 && got.StatusCode != want {
		b.Errorf("%s: %d %s, but it should be %d", call, got.StatusCode, text, want)
	}
	if got.Header.Get("WWW-Authenticate") != "" {
		b.Errorf("%s: the browser would open a window of its own", call)
	}
	return answer{got.Header, string(text)}
}

// has looks into the cart.
func (b *browser) has(powders int) {
	b.Helper()
	want := "[]"
	if powders > 0 {
		want = fmt.Sprintf(`[{"id":"MU-111","itemId":"MU-111","quantity":%d,"unitPrice":7.25}]`, powders)
	}
	if got := b.do(200, "GET /api/cart").text; got != want {
		b.Errorf("in the cart is %s, but it should be %s", got, want)
	}
}

func TestCodeAndFileHaveTheSameCalls(t *testing.T) {
	code := map[string]string{}
	for _, route := range (&storefront.Door{}).Routes() {
		code[route.Pattern] = ""
	}
	if file := open(t).file; !maps.Equal(code, file.Tags) {
		t.Errorf("the code has %v\nand the file %v", code, file.Tags)
	}
}

func TestTheListComesInPages(t *testing.T) {
	b := open(t)
	ids := func(query string) (list []string) {
		var products []struct{ ID string }
		if err := json.Unmarshal([]byte(b.do(200, "GET /api/catalogue?"+query).text), &products, json.MatchCaseInsensitiveNames(true)); err != nil {
			t.Error(err)
		}
		for _, p := range products {
			list = append(list, p.ID)
		}
		return list
	}
	all, two := ids(""), ids("categories=Bowls,Brushes")
	if want := slices.Concat(ids("size=11"), ids("size=11&page=2"), ids("size=11&page=3")); !slices.Equal(all, want) {
		t.Errorf("the list is %v, and its pages are %v", all, want)
	}
	if none := ids("size=11&page=1000"); len(none) != 0 {
		t.Errorf("behind the end is %v", none)
	}
	if bowls := ids("categories=Bowls"); len(two) != len(bowls)+len(ids("categories=Brushes")) || !slices.Contains(two, bowls[0]) {
		t.Errorf("in two categories are %v", two)
	}
	b.do(400, "GET /api/catalogue?size=1001")
}

// strict is a cart service that refuses every change.
type strict struct{ shop.Carts }

func (strict) SaveCart(context.Context, shop.Cart) (shop.Cart, error) {
	return shop.Cart{}, &shop.Problem{Kind: shop.Invalid, Message: "No."}
}

// Every call comes from a customer, from a stranger, from a page of another
// site, with too little or too much in it, and while no service answers. Each
// answer has to be in the file, and in the end no answer is left in the file
// that never came.
func TestEveryAnswerIsInTheFile(t *testing.T) {
	t.Parallel() // saving a password is slow on purpose
	b := open(t)
	me := b.do(201, mimi).id()
	b.do(201, lane)
	b.do(201, card)
	b.do(201, powder)
	number := b.do(201, "POST /api/orders").id()
	later := b.twin()

	calls := []string{
		"GET /api/config", "GET /api/catalogue?categories=Bowls,Brushes&size=2&page=2", "GET /api/catalogue/MU-111", "GET /api/catalogue/images/MU-111.svg",
		powder, `POST /api/cart/update {"id":"MU-111","quantity":2}`, "GET /api/cart", "DELETE /api/cart/MU-111", "DELETE /api/cart",
		mimi, `POST /api/newsletter {"email":"mimi@example.com"}`, "GET /api/profile", "GET /api/customers/" + me,
		lane, "GET /api/address", "DELETE /api/addresses/address", card, "GET /api/card", "DELETE /api/cards/card",
		"POST /api/orders", "GET /api/orders", "GET /api/orders/" + number, "POST /api/login", "POST /api/logout", "GET /api/logout",
	}
	for _, call := range calls {
		b.do(0, call)
		b.stranger().do(0, call)
		b.stranger().do(0, call, "Sec-Fetch-Site", "cross-site")
		if empty, _, full := strings.Cut(call, "{"); full {
			b.do(400, empty+"{}")
			b.do(413, empty+`{"id":"`+strings.Repeat("x", 64<<10)+`"}`)
		}
	}

	b.do(401, "POST /api/login", "Authorization", "")
	b.do(200, "POST /api/login")
	old := `"x"`
	for _, call := range []string{"GET /api/config", "GET /api/catalogue", "GET /api/catalogue/MU-111"} {
		tag := b.do(200, call, "If-None-Match", old).Get("ETag") // another answer has another tag
		b.do(304, call, "If-None-Match", "W/"+tag)               // as a proxy that compresses writes it
		old = tag
	}
	b.do(400, "GET /api/catalogue?size=0")
	b.do(404, "GET /api/catalogue/x")
	b.do(404, "GET /api/catalogue/images/x.svg")
	b.do(404, `POST /api/cart {"id":"x"}`)
	b.do(404, `POST /api/cart/update {"id":"x","quantity":1}`)
	b.do(404, "GET /api/customers/"+me) // somebody else
	b.do(404, "GET /api/orders/"+number)

	b.do(409, "POST /api/orders") // nothing is in the cart
	b.do(201, powder)
	carts := b.Shop.Carts
	b.Shop.Carts = strict{carts}
	b.do(400, "DELETE /api/cart/MU-111")
	b.do(400, "DELETE /api/cart")
	b.Shop.Carts = carts
	b.do(200, "DELETE /api/addresses/address")
	b.do(404, "GET /api/address")
	b.do(400, "POST /api/orders")
	b.do(201, lane)
	b.do(200, "DELETE /api/cards/card")
	b.do(404, "GET /api/card")
	b.do(201, `POST /api/card {"longNum":2,"expires":"12/30"}`)
	b.do(402, "POST /api/orders")
	b.do(201, card)
	b.twin().do(201, "POST /api/orders")
	b.do(201, strings.Replace(mimi, "mimi", "lili", 1)) // who gets this cart, although it is an order by now
	b.do(404, "POST /api/orders")

	nowhere := map[string]*url.URL{}
	for _, part := range config.Parts {
		nowhere[part] = &url.URL{Scheme: "http", Host: "127.0.0.1:1"}
	}
	service.Use(b.Shop, nowhere, web.NewMetrics())
	for _, call := range calls {
		later.do(0, call)
	}
	for name := range b.file.Unseen.Range {
		t.Errorf("the answer %v never came", name)
	}
}

func TestTwoPurchasesAreTwoOrders(t *testing.T) {
	b := open(t)
	b.do(200, "POST /api/login")
	var orders []string
	for range 2 {
		b.do(201, powder)
		orders = append(orders, b.do(201, "POST /api/orders").text)
		b.do(200, "DELETE /api/cart") // the page does this after every order
	}
	if list := b.do(200, "GET /api/orders").text; list != "["+orders[1]+","+orders[0]+"]" {
		t.Errorf("the orders are %s, but they should be %s", list, orders)
	}
}

// Somebody clicks twice, or the answer gets lost. Then the browser sends the
// cookie from before the order.
func TestOneCartIsOneOrder(t *testing.T) {
	b := open(t)
	b.do(200, "POST /api/login")
	b.do(201, powder)
	var wg sync.WaitGroup
	answers := make([]string, 3)
	for i := range answers {
		again := b.twin()
		wg.Go(func() { answers[i] = again.do(201, "POST /api/orders").text })
	}
	wg.Wait()
	last := b.twin().do(201, "POST /api/orders").text
	for _, text := range answers {
		if text != last {
			t.Errorf("the same cart gave %s and %s", text, last)
		}
	}
	b.has(0)
	b.do(201, powder) // for the next order
	b.has(1)
}

// Prices may change at any time, so a browser asks for them again. Pictures
// hardly ever change.
func TestWhatABrowserMayKeep(t *testing.T) {
	b := open(t)
	for call, want := range map[string]string{
		"GET /api/config": "no-cache", "GET /api/catalogue": "no-cache", "GET /api/catalogue/MU-111": "no-cache", "GET /api/cart": "no-store",
		"GET /api/catalogue/images/MU-111.svg": "public, max-age=300",
	} {
		if got := b.do(200, call).Get("Cache-Control"); got != want {
			t.Errorf("%s has %q", call, got)
		}
	}
}

// A drawing that is opened alone is a document.
func TestADrawingRunsNothing(t *testing.T) {
	policy := open(t).do(200, "GET /api/catalogue/images/MU-111.svg").Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "sandbox") {
		t.Errorf("the policy is %q", policy)
	}
}

// neverOrdered is a cart service that does not answer just after an order.
type neverOrdered struct{ shop.Carts }

func (s neverOrdered) SaveCart(ctx context.Context, c shop.Cart) (shop.Cart, error) {
	if c.State == shop.Ordered {
		return shop.Cart{}, errors.New("gone")
	}
	return s.Carts.SaveCart(ctx, c)
}

// The cart looks open then, although it is an order. Its owner must not get
// stuck with it.
func TestACartThatIsAnOrderAlreadyIsLeftBehind(t *testing.T) {
	b := open(t)
	b.Carts = neverOrdered{b.Carts}
	b.do(200, "POST /api/login")
	b.do(201, powder)
	old := b.twin()
	b.do(201, "POST /api/orders")
	old.do(201, powder)
	old.do(409, "POST /api/orders")
	old.has(0)
	old.do(201, powder)
	old.do(201, "POST /api/orders")
}

// What is the same for everybody comes without a cookie, so that it can be kept.
func TestOnlyTheFirstLookAtTheCartSetsACookie(t *testing.T) {
	b := open(t)
	var set []int
	for i, call := range []string{
		"GET /api/config", "GET /api/catalogue", "GET /api/catalogue/MU-111", "GET /api/catalogue/images/MU-111.svg",
		"GET /api/cart", "GET /api/cart", "DELETE /api/cart", "GET /api/catalogue",
	} {
		if b.do(200, call).Get("Set-Cookie") != "" {
			set = append(set, i)
		}
	}
	if !slices.Equal(set, []int{4}) {
		t.Errorf("the calls %v set a cookie", set)
	}
}

func TestQuickClicksGoIntoOneCart(t *testing.T) {
	b := open(t)
	b.has(0)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { b.do(201, powder) })
	}
	wg.Wait()
	b.has(5)
}

func TestMoreThan99PiecesAre99(t *testing.T) {
	b := open(t)
	b.do(201, `POST /api/cart {"id":"MU-111","quantity":100}`)
	b.has(99)
	b.do(201, powder)
	b.has(99)
	b.do(200, `POST /api/cart/update {"id":"MU-111","quantity":5000}`)
	b.has(99)
}

func TestSigningInKeepsTheCartAndSigningOutForgetsIt(t *testing.T) {
	b := open(t)
	b.do(201, powder)
	b.do(200, "POST /api/login")
	b.has(1)
	b.do(200, "GET /api/logout", "Sec-Fetch-Site", "none") // typed into the address bar
	b.do(401, "GET /api/profile")
	b.has(0)
}

// A name can come with one byte for each letter, as older code writes it, and a
// password as UTF-8.
func TestLettersWithAnAccentCanSignIn(t *testing.T) {
	t.Parallel() // saving a password is slow on purpose
	b := open(t)
	b.do(201, strings.NewReplacer("mimi", "zo\u00eb", "purr", "cr\u00e8me").Replace(mimi))
	b.do(200, "POST /api/login", "Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("zo\xeb:cr\u00e8me")))
}

func TestAChangedCookieIsAStranger(t *testing.T) {
	b := open(t)
	b.do(201, powder)
	b.do(200, "POST /api/login")
	parts := strings.Split(b.Jar.Cookies(address)[0].Value, ".")
	for i, part := range parts {
		parts[i] = "9" + part
		b.Jar.SetCookies(address, []*http.Cookie{{Name: "mushop", Value: strings.Join(parts, "."), Path: "/"}})
		parts[i] = part
		b.do(401, "GET /api/profile")
		b.has(0)
	}
}

func TestASignInEndsAfter12Hours(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := open(t)
		b.do(201, powder)
		b.do(200, "POST /api/login")
		time.Sleep(12*time.Hour - time.Second)
		b.do(200, "GET /api/profile")
		time.Sleep(time.Second)
		b.do(401, "GET /api/profile")
		b.has(1)
	})
}

func TestSomebodyWhoComesEveryDayKeepsTheCart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := open(t)
		for day := range 5 {
			b.do(201, powder)
			b.has(day + 1)
			time.Sleep(24 * time.Hour)
		}
	})
}

// The pages read a date as JavaScript writes it, and count what is in a list.
func TestAnswersHaveTheFormThatThePagesNeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // here it is midnight, without a fraction of a second
		b := open(t)
		b.do(200, "POST /api/login")
		empty := b.do(200, "GET /api/orders").text + b.do(200, "GET /api/cart").text + b.do(200, "GET /api/catalogue?categories=Dogs").text
		b.do(201, `POST /api/cart {"id":"MU-141","quantity":10}`)
		order := b.do(201, "POST /api/orders")
		time.Sleep(10 * time.Second)
		for _, c := range []struct{ got, want string }{
			{empty, `[][][]`},
			{b.do(200, "GET /api/catalogue/MU-141").text, `"price":64.00,`},
			{order.text, `"orderDate":"2000-01-01T00:00:00.000Z","total":644.99,`},
			{order.text, `"shipment":null`},
			{b.do(200, "GET /api/orders/"+order.id()).text, `"shipment":{"id":`},
		} {
			if !strings.Contains(c.got, c.want) {
				t.Errorf("there is no %s in %s", c.want, c.got)
			}
		}
	})
}

func TestACardNumberIsForgotten(t *testing.T) {
	var seen bytes.Buffer // the log and every answer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewJSONHandler(&seen, &slog.HandlerOptions{Level: slog.LevelDebug})))
	b := open(t)
	for _, call := range []string{
		"POST /api/login", `POST /api/card {"longNum":1234567890123456,"expires":1230}`,
		`POST /api/card {"longNum":"1234-5678-9012-3456","expires":""}`, `POST /api/card {"longNum":"1234567890123456","expires":["never read"]}`,
		card, "GET /api/card", powder, "POST /api/orders", "GET /api/orders",
	} {
		fmt.Fprintln(&seen, b.do(0, call))
	}
	text := strings.NewReplacer(" ", "", "-", "").Replace(seen.String())
	for part, want := range map[string]int{"12345678": 0, "56789012": 0, "90123456": 0, "neverread": 0, "************3456": 5} { // five answers show the card
		if got := strings.Count(text, part); got != want {
			t.Errorf("%s is %d times in the log and the answers, not %d times: %s", part, got, want, text)
		}
	}
}

func TestTheNameOfAPictureSaysItsType(t *testing.T) {
	b, files := open(t), fstest.MapFS{"products.json": {Data: []byte("[]")}, "images/a.html": {}}
	types := map[string]string{
		"a.svg": "image/svg+xml", "a.png": "image/png", "a.jpg": "image/jpeg", "a.JPEG": "image/jpeg", "a.webp": "image/webp", "a.avif": "image/avif",
	}
	for name := range types {
		files["images/"+name] = &fstest.MapFile{}
	}
	b.Catalogue, _ = sample.OpenCatalogue(files)
	for name, want := range types {
		if got := b.do(200, "GET /api/catalogue/images/"+name).Get("Content-Type"); got != want {
			t.Errorf("%s has the type %s", name, got)
		}
	}
	b.do(404, "GET /api/catalogue/images/a.html")
}

// halfAPicture is a catalogue that goes away in the middle of an answer.
type halfAPicture struct{ shop.Catalogue }

func (halfAPicture) Image(context.Context, string) (shop.Image, error) {
	return shop.Image{Body: io.NopCloser(io.MultiReader(strings.NewReader("<svg"), iotest.ErrReader(errors.New("gone"))))}, nil
}

// A browser keeps a picture for five minutes. Only a broken connection tells it
// that a part is missing.
func TestHalfAPictureIsNotAWholeOne(t *testing.T) {
	b := open(t)
	b.Catalogue = halfAPicture{}
	if got, err := b.Get(address.String() + "/api/catalogue/images/a.svg"); err == nil {
		if text, err := io.ReadAll(got.Body); err == nil {
			t.Errorf("the browser takes %q for a picture", text)
		}
	}
}
