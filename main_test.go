package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/junior/mushop-api/internal/config"
	"github.com/junior/mushop-api/internal/web"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	m.Run()
}

// newShop makes a program with some settings, and open starts it.
func newShop(t *testing.T, settings map[string]string) http.Handler {
	t.Helper()
	c, err := config.Read(func(name string) string { return settings[name] })
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(c, web.NewMetrics())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func open(t *testing.T, settings map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(newShop(t, settings))
	t.Cleanup(server.Close)
	return server
}

// person is somebody with a browser.
type person struct {
	t    *testing.T
	shop string
	http.Client
}

func newPerson(t *testing.T, shop string) *person {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &person{t, shop, http.Client{Jar: jar, CheckRedirect: stay}}
}

// send sends a call, with headers as pairs of name and value.
func (p *person) send(method, path, body string, headers ...string) (*http.Response, string) {
	p.t.Helper()
	r, err := http.NewRequestWithContext(p.t.Context(), method, p.shop+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	res, err := p.Do(r)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	return res, string(data)
}

// expect sends a call and compares the status. It returns the body.
func (p *person) expect(status int, method, path, body string, headers ...string) string {
	p.t.Helper()
	res, got := p.send(method, path, body, headers...)
	if res.StatusCode != status {
		p.t.Fatalf("%s %s: got %d %.300s, want %d", method, path, res.StatusCode, got, status)
	}
	return got
}

// list lets an agent put a list together, and returns its id.
func (p *person) list(product string, quantity int) string {
	p.t.Helper()
	body := fmt.Sprintf(`{"line_items":[{"item":{"id":%q},"quantity":%d}]}`, product, quantity)
	var made struct {
		ID   string `json:"id"`
		Link string `json:"continue_url"`
	}
	if err := json.Unmarshal([]byte(p.expect(201, "POST", "/api/ucp/checkout-sessions", body, p.agent()...)), &made); err != nil {
		p.t.Fatal(err)
	}
	if made.Link != p.shop+"/api/checkout/"+made.ID {
		p.t.Fatalf("the link is %q", made.Link)
	}
	return made.ID
}

func (p *person) agent() []string {
	return []string{"UCP-Agent", `profile="` + p.shop + `/api/ucp/guest-profile.json"`}
}

const html = "text/html"

func TestAloneItIsAWholeShop(t *testing.T) {
	p := newPerson(t, open(t, nil).URL)
	if res, _ := p.send("GET", "/", ""); res.Header.Get("Location") != "/api/" {
		t.Errorf("without a storefront, the front door leads to %q", res.Header.Get("Location"))
	}
	if start := p.expect(200, "GET", "/api/", ""); strings.Count(start, " sample\n") != 4 {
		t.Errorf("the start page says %s", start)
	}
	p.expect(200, "GET", "/api/", "", "Accept", html)
	p.expect(200, "GET", "/api/catalogue", "")
	p.expect(200, "GET", "/.well-known/ucp", "")
	p.expect(200, "GET", "/api/checkout/"+p.list("MU-111", 2), "", "Accept", html)
	p.expect(404, "GET", "/index.html", "")
	p.expect(404, "GET", "/api/nothing", "")
	p.expect(405, "GET", "/api/helper", "")
	talk := `{"threadId":"t","runId":"r","messages":[{"id":"1","role":"user","content":"find a brush"}],"tools":[],"context":[]}`
	if got := p.expect(200, "POST", "/api/helper", talk, "Content-Type", "application/json"); !strings.Contains(got, "RUN_FINISHED") {
		t.Errorf("the helper says %s", got)
	}
}

func TestPagesOfOthersCannotUseIt(t *testing.T) {
	p := newPerson(t, open(t, map[string]string{"MUSHOP_PUBLIC_URL": "https://shop.example.com"}).URL)
	for _, path := range []string{"/api/helper", "/api/ucp/mcp", "/api/cart", "/api/checkout/a_x"} {
		p.expect(403, "POST", path, "{}", "Origin", "https://other.example.com", "Sec-Fetch-Site", "cross-site")
		if res, _ := p.send("POST", path, "{}", "Origin", "https://shop.example.com"); res.StatusCode == 403 {
			t.Errorf("%s refuses the shop's own page", path)
		}
	}
}

// The log says what was called and what went wrong. It never says who somebody
// is, what they typed, or the id of a cart, an account or an order.
func TestTheLogKnowsNobody(t *testing.T) {
	defer slog.SetDefault(slog.Default())
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret "+r.URL.String(), http.StatusInternalServerError)
	}))
	defer broken.Close()
	for _, with := range []string{"samples", "services", "broken services"} {
		var log bytes.Buffer
		slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
		var settings map[string]string
		var parts map[string]*httptest.Server
		switch with {
		case "services":
			settings, parts = split(t)
		case "broken services":
			settings = map[string]string{"MUSHOP_CATALOGUE": broken.URL, "MUSHOP_CART": broken.URL, "MUSHOP_CUSTOMER": broken.URL, "MUSHOP_ORDER": broken.URL, "MUSHOP_HELPER": broken.URL}
		}
		shop := open(t, settings)
		p := newPerson(t, shop.URL)
		for _, call := range []string{
			`POST /api/register {"username":"secret","password":"secret","firstName":"secret","lastName":"secret","email":"secret@example.com"}`,
			`POST /api/address {"number":"9","street":"secret","city":"secret","postcode":"12345","country":"USA"}`,
			`POST /api/card {"longNum":"secret 4111","expires":"12/30","ccv":"123"}`,
			`POST /api/cart {"id":"MU-111"}`, `POST /api/cart {"id":"secret"}`, "GET /api/cart", "POST /api/orders", "GET /api/orders", "GET /api/orders/secret", "GET /api/customers/secret",
			"GET /api/catalogue?categories=secret", "GET /api/catalogue/secret", "GET /api/catalogue/images/secret.svg", "GET /api/checkout/a_secret", "GET /api/ucp/checkout-sessions/a_secret", "GET /secret",
			`POST /api/ucp/catalog/search {"query":"secret"}`, `POST /api/ucp/checkout-sessions {"line_items":[{"item":{"id":"MU-111"},"quantity":1}],"buyer":{"email":"secret@example.com"}}`,
			`POST /api/ucp/mcp {"jsonrpc":"2.0","id":"secret","method":"secret"}`,
			`POST /api/helper {"threadId":"secret","runId":"secret","messages":[{"role":"user","content":"find a secret brush"}]}`,
		} {
			method, rest, _ := strings.Cut(call, " ")
			path, body, _ := strings.Cut(rest, " ")
			p.send(method, path, body, append(p.agent(), "MCP-Protocol-Version", "2025-11-25")...)
		}
		shop.Close() // the last line is written after the answer
		for _, part := range parts {
			part.Close()
		}
		if found := regexp.MustCompile(`.*(secret|[acp]_[A-Z2-7]{26}|"[A-Z2-7]{5}-[A-Z2-7]{5}").*`).FindString(log.String()); found != "" || log.Len() < 1000 {
			t.Errorf("with %s the log of %d bytes has %s", with, log.Len(), found)
		}
	}
}

// Nobody keeps what belongs to one visitor, and nothing here is a page that
// another site can show or that runs a script by accident.
func TestEveryDoorHasTheHeaders(t *testing.T) {
	p := newPerson(t, open(t, nil).URL)
	for _, call := range []string{
		"GET /api/", "GET /api/config", "GET /api/cart", "PATCH /api/cart", "GET /api/profile", "GET /api/nothing", "GET /api/catalogue/images/MU-111.svg", "GET /api/checkout/a_x",
		"GET /.well-known/ucp", "GET /api/ucp/guest-profile.json", "GET /api/ucp/checkout-sessions/a_x", "POST /api/ucp/mcp", "POST /api/ucp/nothing", "POST /api/helper",
	} {
		method, path, _ := strings.Cut(call, " ")
		res, _ := p.send(method, path, "")
		h := res.Header
		if h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") || h.Get("Referrer-Policy") == "" ||
			h.Get("Cache-Control") != "no-store" && (h.Get("Cache-Control") == "" || h.Get("Set-Cookie") != "") {
			t.Errorf("%s has the headers %v", call, h)
		}
	}
}

func TestBehindHTTPSTheCookieIsForHTTPSOnly(t *testing.T) {
	for address, want := range map[string]bool{"https://shop.example.com": true, "http://shop.example.com": false} {
		p := newPerson(t, open(t, map[string]string{"MUSHOP_PUBLIC_URL": address}).URL)
		res, _ := p.send("POST", "/api/cart", `{"id":"MU-111"}`)
		if got := res.Cookies(); len(got) != 1 || got[0].Secure != want {
			t.Errorf("at %s the cookie is %v", address, got)
		}
	}
}

func TestTheStartPageSaysWhatIsConnected(t *testing.T) {
	const away = "http://127.0.0.1:1"
	for _, c := range []struct {
		settings   map[string]string
		has, lacks string
	}{
		{nil, "docker compose up", "coolcat"},
		{map[string]string{"MUSHOP_STOREFRONT": away}, "coolcat", "docker compose up"},
		{map[string]string{"MUSHOP_STOREFRONT": away, "MUSHOP_CUSTOMER": away}, "Open the shop", "coolcat"},
		{nil, "no AI", "An AI agent answers here"},
		{map[string]string{"MUSHOP_HELPER": away}, "An AI agent answers here", "no AI"},
		{map[string]string{"MUSHOP_HELPER": "none"}, "Let your own assistant shop here", "Ask the shop's helper"},
	} {
		p := newPerson(t, open(t, c.settings).URL)
		if got := p.expect(200, "GET", "/api/", "", "Accept", html); !strings.Contains(got, c.has) || strings.Contains(got, c.lacks) {
			t.Errorf("with %v the page lacks %q or has %q", c.settings, c.has, c.lacks)
		}
	}
}

func TestThePagesKnowWhoAnswersAndTheSampleCustomer(t *testing.T) {
	const away, guest = "http://127.0.0.1:1", `"guest":{"username":"coolcat","password":"coolcat"}`
	for _, c := range []struct {
		settings   map[string]string
		host, want string
	}{
		{nil, "localhost:8080", `{"chat":"rules",` + guest + `}`},
		{map[string]string{"MUSHOP_CUSTOMER": away}, "localhost:8080", `{"chat":"rules"}`},
		{map[string]string{"MUSHOP_HELPER": away}, "localhost:8080", `{"chat":"agent",` + guest + `}`},
		{map[string]string{"MUSHOP_HELPER": "none"}, "localhost:8080", `{` + guest + `}`},
		{map[string]string{"MUSHOP_HELPER": away, "MUSHOP_HELPER_RUNS": "0"}, "localhost:8080", `{` + guest + `}`},
		{map[string]string{"MUSHOP_HELPER_RUNS": "0"}, "localhost:8080", `{"chat":"rules",` + guest + `}`}, // it is for an agent
		// The helper answers only the shop's own pages. Nobody has said that these are its pages.
		{nil, "shop.test", `{` + guest + `}`},
		{map[string]string{"MUSHOP_PUBLIC_URL": "http://shop.test"}, "shop.test", `{"chat":"rules",` + guest + `}`},
		{map[string]string{"MUSHOP_PUBLIC_URL": "http://shop.test"}, "other.test", `{` + guest + `}`},
	} {
		shop, w := newShop(t, c.settings), httptest.NewRecorder()
		settings := httptest.NewRequest("GET", "http://"+c.host+"/api/config", nil)
		settings.Header.Set("Referer", "http://"+c.host+"/about.html")
		shop.ServeHTTP(w, settings)
		if got := w.Body.String(); w.Code != 200 || got != c.want {
			t.Errorf("with %v at %s the pages are told %d %s", c.settings, c.host, w.Code, got)
		}
		question := httptest.NewRequest("POST", "http://"+c.host+"/api/helper", strings.NewReader("{}"))
		question.Header.Set("Origin", "http://"+c.host)
		w = httptest.NewRecorder()
		shop.ServeHTTP(w, question)
		if heard := w.Code != 403 && w.Code != 404; heard != strings.Contains(c.want, "chat") {
			t.Errorf("with %v at %s the helper says %d %s", c.settings, c.host, w.Code, w.Body)
		}
	}
}

func TestTheStorefrontIsBehindIt(t *testing.T) {
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "page "+r.URL.Path) }))
	defer pages.Close()
	p := newPerson(t, open(t, map[string]string{"MUSHOP_STOREFRONT": pages.URL}).URL)
	for path, want := range map[string]string{"/": "page /", "/cart.html": "page /cart.html", "/.well-known/other": "page /.well-known/other"} {
		if got := p.expect(200, "GET", path, ""); got != want {
			t.Errorf("%s is %q", path, got)
		}
	}
	p.expect(404, "GET", "/api/nothing", "")
}

// split starts one program for each part of the shop. It returns the settings of
// a shop that uses them, and the parts.
func split(t *testing.T) (settings map[string]string, parts map[string]*httptest.Server) {
	settings, parts = map[string]string{"MUSHOP_SECRET": strings.Repeat("s", 32)}, map[string]*httptest.Server{}
	for _, part := range config.Parts {
		parts[part] = open(t, map[string]string{"MUSHOP_SERVE": part})
		settings["MUSHOP_"+strings.ToUpper(part)] = parts[part].URL
	}
	return settings, parts
}

// register makes somebody who can order.
func (p *person) register() {
	p.t.Helper()
	p.expect(201, "POST", "/api/register", `{"username":"kitty","password":"kitty","firstName":"K","lastName":"Itty","email":"kitty@example.com"}`)
	p.expect(201, "POST", "/api/address", `{"number":"9","street":"Lives Lane","city":"Purrville","postcode":"12345","country":"USA"}`)
	p.expect(201, "POST", "/api/card", `{"longNum":"4111111111111111","expires":"12/30","ccv":"123"}`)
}

func TestEveryPartCanBeAService(t *testing.T) {
	settings, _ := split(t)
	// Two copies of the shop know the same people and carts.
	one, two := open(t, settings), open(t, settings)
	p := newPerson(t, one.URL)
	if start := p.expect(200, "GET", "/api/", ""); strings.Count(start, " service, answers\n") != 4 || strings.Contains(start, "coolcat") {
		t.Errorf("the start page says %s", start)
	}
	id := p.list("MU-111", 2)
	_, version, _ := strings.Cut(p.expect(200, "GET", "/api/checkout/"+id, "", "Accept", html), `name="version" value="`)
	version, _, _ = strings.Cut(version, `"`)
	p.expect(303, "POST", "/api/checkout/"+id, "version="+version, "Content-Type", "application/x-www-form-urlencoded")
	cart := p.expect(200, "GET", "/api/cart", "")

	p.shop = two.URL
	p.Jar.SetCookies(mustURL(t, two.URL), p.Jar.Cookies(mustURL(t, one.URL)))
	if got := p.expect(200, "GET", "/api/cart", ""); got != cart || !strings.Contains(got, "MU-111") {
		t.Errorf("one copy has the cart %s, the other %s", cart, got)
	}
	p.register()
	p.expect(201, "POST", "/api/orders", "")
	if got := p.expect(200, "GET", "/api/ucp/checkout-sessions/"+id, "", p.agent()...); !strings.Contains(got, `"status":"completed"`) {
		t.Errorf("the agent sees %s", got)
	}
}

// An order brings everything about its products along, so it can be larger than
// what a visitor may send.
func TestAPartReadsLargeOrders(t *testing.T) {
	p := newPerson(t, open(t, map[string]string{"MUSHOP_SERVE": "order"}).URL)
	order := `{"cart":"p_1","customer":{"id":"c_1","card":{"lastFour":"1111","expires":"1/30"}},"items":[{"product":{"id":"P-1","title":"One","text":"` + strings.Repeat("long ", 30_000) + `","price":100},"quantity":1,"total":100}]}`
	p.expect(201, "POST", "/orders", order, "Content-Type", "application/json")
}

// The README has a table of this.
func TestWithoutOnePartTheRestGoesOn(t *testing.T) {
	calls := []struct{ name, method, path, body string }{
		{"products", "GET", "/api/catalogue", ""},
		{"cart", "GET", "/api/cart", ""},
		{"change", "POST", "/api/cart/update", `{"id":"MU-141","quantity":3}`},
		{"add", "POST", "/api/cart", `{"id":"MU-202"}`},
		{"address", "GET", "/api/address", ""},
		{"orders", "GET", "/api/orders", ""},
		{"order", "POST", "/api/orders", ""},
		{"search", "POST", "/api/ucp/catalog/search", `{"query":"brush"}`},
		{"list", "POST", "/api/ucp/checkout-sessions", `{"line_items":[{"item":{"id":"MU-111"},"quantity":1}]}`},
	}
	for away, want := range map[string]string{
		"catalogue": "products cart add order search list",
		"cart":      "cart change add order list",
		"customer":  "address order",
		"order":     "orders order",
	} {
		settings, parts := split(t)
		p := newPerson(t, open(t, settings).URL)
		p.register()
		p.expect(201, "POST", "/api/cart", `{"id":"MU-141"}`)
		parts[away].Close()
		var gone []string
		for _, call := range calls {
			if res, body := p.send(call.method, call.path, call.body, p.agent()...); res.StatusCode == http.StatusServiceUnavailable && strings.Contains(body, "does not answer. Try again in a moment.") {
				gone = append(gone, call.name)
			} else if res.StatusCode >= 400 {
				t.Errorf("without %s: %s gives %d %s", away, call.name, res.StatusCode, body)
			}
		}
		if got := strings.Join(gone, " "); got != want {
			t.Errorf("without %s: these do not work: %s, want %s", away, got, want)
		}
		if start := p.expect(200, "GET", "/api/", ""); strings.Count(start, "does not answer") != 1 {
			t.Errorf("without %s: the start page says %s", away, start)
		}
	}
}

func mustURL(t *testing.T, address string) *url.URL {
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOtherProducts(t *testing.T) {
	folder := t.TempDir()
	const products = `[{"id":"XX-1","title":"Only Thing","description":"There is nothing else.","brand":"None","price":100,"stock":1,"categories":["Cat Brushes"],"images":[]}]`
	if err := os.WriteFile(filepath.Join(folder, "products.json"), []byte(products), 0o600); err != nil {
		t.Fatal(err)
	}
	p := newPerson(t, open(t, map[string]string{"MUSHOP_PRODUCTS": folder}).URL)
	if got := p.expect(200, "GET", "/api/catalogue", ""); !strings.Contains(got, "Only Thing") || strings.Contains(got, "MU-111") {
		t.Errorf("got %s", got)
	}
	for _, wrong := range []string{t.TempDir(), "/no/such/folder"} {
		_, err := newHandler(config.Config{Serve: "shop", Products: wrong}, web.NewMetrics())
		if err == nil || !strings.Contains(err.Error(), "MUSHOP_PRODUCTS") {
			t.Errorf("%s: the error is %v", wrong, err)
		}
	}
}

// A part of the shop has no pages and no helper, so its log speaks of none.
func TestAPartStartsAndStops(t *testing.T) {
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	ctx, stop := context.WithCancel(t.Context())
	stop()
	settings := map[string]string{"MUSHOP_LISTEN": "127.0.0.1:0", "MUSHOP_OPS_LISTEN": "127.0.0.1:0", "MUSHOP_SERVE": "catalogue"}
	if err := run(ctx, func(name string) string { return settings[name] }); err != nil {
		t.Fatal(err)
	}
	if line, _, _ := strings.Cut(log.String(), "\n"); !strings.Contains(line, `"serves":"catalogue"`) || regexp.MustCompile("public|helper").MatchString(line) {
		t.Errorf("the log says %s", line)
	}
}

func TestItStartsAndStops(t *testing.T) {
	read, write := io.Pipe()
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewJSONHandler(write, nil)))
	ctx, stop := context.WithCancel(t.Context())
	catalogue := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		stop() // while somebody waits for the start page, which asks here
		time.Sleep(100 * time.Millisecond)
	}))
	defer catalogue.Close()
	settings := map[string]string{"MUSHOP_LISTEN": "127.0.0.1:0", "MUSHOP_OPS_LISTEN": "127.0.0.1:0", "MUSHOP_CATALOGUE": catalogue.URL}
	ended := make(chan error, 1)
	go func() {
		ended <- run(ctx, func(name string) string { return settings[name] })
		write.Close()
	}()
	log := bufio.NewReader(read)
	line, err := log.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	go io.Copy(io.Discard, log)
	var at struct{ Address, Health, Public, Helper string }
	if err := json.Unmarshal([]byte(line), &at, json.MatchCaseInsensitiveNames(true)); err != nil {
		t.Fatal(err)
	}
	if at.Public != "only localhost" || at.Helper != "rules" {
		t.Errorf("the log says %s", line)
	}
	p := newPerson(t, "http://"+at.Health)
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		p.expect(200, "GET", path, "")
	}
	p.shop = "http://" + at.Address
	p.expect(404, "GET", "/metrics", "") // that is not for everybody
	p.expect(200, "GET", "/api/", "")
	p.CloseIdleConnections()
	if err := <-ended; err != nil {
		t.Errorf("it ended with %v", err)
	}
	if err := run(t.Context(), func(string) string { return "nothing" }); err == nil {
		t.Error("it starts with wrong settings")
	}
}
