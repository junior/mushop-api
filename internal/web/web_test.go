package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/trace"
	"github.com/junior/mushop-api/internal/web"
)

var (
	public = &url.URL{Scheme: "https", Host: "shop.example.com"}
	fine   = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "fine") })
)

// ask sends a request like "GET /". The headers come in pairs of name and
// value, and an empty value is no header.
func ask(h http.Handler, call, body string, header ...string) *httptest.ResponseRecorder {
	method, address, _ := strings.Cut(call, " ")
	r, w := httptest.NewRequest(method, address, strings.NewReader(body)), httptest.NewRecorder()
	for i := 0; i < len(header); i += 2 {
		if header[i+1] != "" {
			r.Header.Set(header[i], header[i+1])
		}
	}
	h.ServeHTTP(w, r)
	return w
}

// logged returns what the log gets from here on.
func logged(t *testing.T) *bytes.Buffer {
	log, old := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(trace.Log{Handler: slog.NewJSONHandler(log, nil)}))
	t.Cleanup(func() { slog.SetDefault(old) })
	return log
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("there is no %s in %s", part, text)
		}
	}
}

func TestChangesFromOtherSitesAreRefused(t *testing.T) {
	for _, c := range []struct {
		method, site, origin string
		want                 int
	}{
		{"POST", "", "", 200}, // a program without a browser
		{"POST", "same-origin", "https://shop.example.com", 200},
		{"POST", "cross-site", "https://example.org", 403},
		{"POST", "same-site", "https://blog.example.com", 403},
		{"DELETE", "cross-site", "null", 403},
		{"POST", "", "https://example.org", 403},
		{"POST", "", "https://shop.example.com", 200}, // a proxy in front has changed the Host header
		{"GET", "cross-site", "", 200},                // a link
	} {
		if got := ask(web.SameSite(public, fine), c.method+" http://shop:8080/", "", "Sec-Fetch-Site", c.site, "Origin", c.origin); got.Code != c.want {
			t.Errorf("%+v: %d %s", c, got.Code, got.Body)
		}
	}
}

func TestOnlyPagesOfTheShopAreAKnownOrigin(t *testing.T) {
	for origin, want := range map[string]int{
		"": 200, "https://shop.example.com": 200, "http://localhost:3000": 200, "http://127.0.0.1:8080": 200, "http://[::1]": 200,
		"http://shop.example.com": 403, "https://shop.example.com:444": 403, "https://localhost.example.org": 403, "null": 403, "%": 403,
	} {
		if got := ask(web.Address{Set: public}.KnownOrigin(fine), "POST /", "", "Origin", origin); got.Code != want {
			t.Errorf("a page from %q: %d %s", origin, got.Code, got.Body)
		}
	}
	log := logged(t)
	ask(web.Address{}.KnownOrigin(fine), "POST /", "", "Origin", "http://192.168.1.5:8080")
	contains(t, log.String(), "MUSHOP_PUBLIC_URL", "http://192.168.1.5:8080")
}

// A page asks for the settings before its visitor asks the helper. What it is
// told then has to hold for the question, too.
func TestAPageThatIsKnownCanAsk(t *testing.T) {
	for _, set := range []*url.URL{nil, public} {
		for _, page := range []string{"https://shop.example.com", "http://localhost:3000", "http://192.168.1.5:8080", "https://example.org"} {
			r := httptest.NewRequest("GET", "http://shop:8080/", nil)
			r.Header.Set("Referer", page+"/cart.html?a=b")
			log := logged(t)
			answered := ask(web.Address{Set: set}.KnownOrigin(fine), "POST /", "", "Origin", page).Code == 200
			if known := (web.Address{Set: set}).KnownPage(r); known != answered {
				t.Errorf("with %v the page %s is known: %t, and it gets an answer: %t", set, page, known, answered)
			}
			if !answered { // whoever runs the shop can see why it has no chat, but not what somebody has read there
				contains(t, log.String(), "MUSHOP_PUBLIC_URL", `"page":"`+page+`"`, "has no chat")
			}
		}
	}
	for _, page := range []string{"%", "about:blank", "null", "/cart.html"} { // KnownOrigin refuses these as well
		r := httptest.NewRequest("GET", "https://shop.example.com/", nil)
		r.Header.Set("Referer", page)
		if (web.Address{Set: public}).KnownPage(r) {
			t.Errorf("the page %q is known", page)
		}
	}
	for _, c := range []struct { // without a Referer, the address of the request has to do
		set  *url.URL
		host string
		want bool
	}{{public, "shop:8080", true}, {nil, "localhost:8080", true}, {nil, "shop:8080", false}} {
		if got := (web.Address{Set: c.set}).KnownPage(&http.Request{Host: c.host}); got != c.want {
			t.Errorf("a page at %s with %v is known: %t", c.host, c.set, got)
		}
	}
}

func TestAddressForLinks(t *testing.T) {
	for _, c := range []struct {
		set        *url.URL
		host, want string
		known      bool
	}{
		{public, "shop:8080", "https://shop.example.com", true},
		{nil, "localhost:8080", "http://localhost:8080", true},
		{nil, "[::1]:8080", "http://[::1]:8080", true},
		{nil, "shop:8080", "http://shop:8080", false}, // the name of a service in a cluster
	} {
		if got, known := (web.Address{Set: c.set}).Of(&http.Request{Host: c.host}); got != c.want || known != c.known {
			t.Errorf("%s: %s, %v", c.host, got, known)
		}
	}
}

func TestABudgetFillsUpAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := web.NewBudget(3, time.Minute)
		for _, c := range []struct {
			after time.Duration
			want  int
		}{{0, 3}, {59 * time.Second, 0}, {time.Second, 1}, {2 * time.Minute, 2}, {24 * time.Hour, 3}} {
			time.Sleep(c.after)
			got := 0
			for b.Take() {
				got++
			}
			if got != c.want {
				t.Errorf("after %v more there were %d, not %d", c.after, got, c.want)
			}
		}
	})
}

func TestPagesComeFromTheStorefrontWithoutCookies(t *testing.T) {
	var got *http.Request
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "b"})
		io.WriteString(w, "a page")
	}))
	target, _ := url.Parse(pages.URL)
	shop := web.Observed(web.NewMetrics(), web.Storefront(target))

	page := ask(shop, "GET /product.html?id=MU-111", "", "Cookie", "mushop=secret", "Authorization", "Basic secret", "Connection", "Upgrade", "Upgrade", "secret")
	if page.Code != 200 || page.Body.String() != "a page" || page.Header().Get("Set-Cookie") != "" {
		t.Errorf("the page is %d %v %s", page.Code, page.Header(), page.Body)
	}
	if got.URL.String() != "/product.html?id=MU-111" || strings.Contains(fmt.Sprint(got.Header), "secret") ||
		got.Header.Get("X-Request-Id") != page.Header().Get("X-Request-Id") || got.Header.Get("X-Forwarded-For") != "192.0.2.1" {
		t.Errorf("the storefront was asked for %s with %v", got.URL, got.Header)
	}
	if head := ask(shop, "HEAD /", ""); head.Code != 200 || got.Method != "HEAD" {
		t.Errorf("HEAD became %s and gave %d", got.Method, head.Code)
	}
	if post := ask(shop, "POST /", ""); post.Code != 405 || got.Method == "POST" {
		t.Errorf("POST gave %d, and the last request was %s", post.Code, got.Method)
	}
	pages.Close()
	if gone := ask(shop, "GET /", ""); gone.Code != 502 || gone.Header().Get("Retry-After") == "" {
		t.Errorf("without the storefront a page is %d %v", gone.Code, gone.Header())
	}
}

// Another shop is a web server with pages like any other, but not if it leads
// back to this one. Here a call goes from the third shop to the first one, from
// there to the second one, and back to the first one.
func TestTheShopIsNotItsOwnStorefront(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewUnstartedServer(nil)
	address := &url.URL{Scheme: "http", Host: server.Listener.Addr().String()}
	first, second, third := web.Storefront(address), web.Storefront(address), web.Storefront(address)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1, 3:
			first.ServeHTTP(w, r)
		case 2:
			second.ServeHTTP(w, r)
		}
	})
	server.Start()
	defer server.Close()
	got := ask(third, "GET /", "")
	if contains(t, got.Body.String(), "MUSHOP_STOREFRONT leads back to the shop"); got.Code != 508 || calls.Load() != 3 {
		t.Errorf("the shops asked each other %d times, and the answer is %d", calls.Load(), got.Code)
	}
}

// A web server that takes a call and then says nothing counts as away.
func TestASilentStorefrontIsAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pages := httptest.NewTestServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		defer func(real http.RoundTripper) { http.DefaultTransport = real }(http.DefaultTransport)
		http.DefaultTransport = pages.Client().Transport // it leads to the test server
		target, _ := url.Parse(pages.URL)
		began := time.Now()
		if got := ask(web.Storefront(target), "GET /", ""); got.Code != 502 || time.Since(began) >= 30*time.Second {
			t.Errorf("after %v a page is %d", time.Since(began), got.Code)
		}
	})
}

// A web server adds the slash of a folder like this, with its own address.
func TestARedirectOfTheStorefrontStaysInTheShop(t *testing.T) {
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.Header.Get("To"), http.StatusMovedPermanently)
	}))
	defer pages.Close()
	target, _ := url.Parse(pages.URL + "/shop")
	for to, want := range map[string]string{
		pages.URL + "/shop/fonts/?a=b":  "/fonts/?a=b",
		"http://127.0.0.1/shop/fonts/":  "/fonts/", // the port in its container can be another one
		"/shop/fonts/":                  "/fonts/",
		"https://example.org/shop/font": "https://example.org/shop/font",
	} {
		if got := ask(web.Storefront(target), "GET /fonts", "", "To", to); got.Code != 301 || got.Header().Get("Location") != want {
			t.Errorf("a redirect to %s gives %d and %s", to, got.Code, got.Header().Get("Location"))
		}
	}
}

func TestTheLogHasNoAddressOfTheStorefront(t *testing.T) {
	log := logged(t)
	if got := ask(web.Storefront(&url.URL{Scheme: "http", Host: "127.0.0.1:1"}), "GET /", ""); got.Code != 502 {
		t.Errorf("the status is %d", got.Code)
	}
	if contains(t, log.String(), "connection refused"); strings.Contains(log.String(), "127.0.0.1") {
		t.Errorf("the log is %s", log)
	}
}

// Whoever asked learns nothing about the reason, and the log does.
func TestAMistakeIsOneAnswerAndOneLine(t *testing.T) {
	for _, h := range []web.Handler{
		func(http.ResponseWriter, *http.Request) error { panic("oops") },
		func(http.ResponseWriter, *http.Request) error { return errors.New("oops") },
	} {
		log, metrics := logged(t), web.NewMetrics()
		got := ask(web.Observed(metrics, h), "GET /", "", "X-Request-Id", "r-1")
		if got.Code != 500 || got.Header().Get("Content-Type") != "application/problem+json" || strings.Contains(got.Body.String(), "oops") {
			t.Errorf("the answer is %d %v %s", got.Code, got.Header(), got.Body)
		}
		contains(t, log.String(), `"error":"oops"`, `"msg":"request","route":"none","method":"GET","status":500,`)
		if n := strings.Count(log.String(), `"request":"r-1"`); n != 2 {
			t.Errorf("%d of the two lines say which request it was: %s", n, log)
		}
		contains(t, ask(metrics, "GET /", "").Body.String(), `mushop_requests_total{route="none",method="any",status="500"} 1`)
	}
}

// Only a broken connection tells the other side that the rest is missing.
func TestHalfAnAnswerIsNotAWholeOne(t *testing.T) {
	for _, reason := range []any{"oops", http.ErrAbortHandler} {
		log := logged(t)
		got, err := httptest.NewTestServer(t, web.Observed(web.NewMetrics(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, "half")
			http.NewResponseController(w).Flush()
			panic(reason)
		}))).Client().Get("http://shop.test/")
		if err != nil {
			t.Fatal(err)
		}
		if text, err := io.ReadAll(got.Body); err == nil {
			t.Errorf("after %v the whole answer is %q", reason, text)
		}
		contains(t, log.String(), `"msg":"request"`)
		if strings.Contains(log.String(), "mistake") != (reason == "oops") { // breaking off on purpose is none
			t.Errorf("after %v the log has %s", reason, log)
		}
	}
}

// An answer that says no may be wrong a second later.
func TestARefusalIsNotKept(t *testing.T) {
	got := ask(web.Handler(func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("ETag", `"a"`)
		w.Header().Set("Cache-Control", "public, max-age=300")
		return &shop.Problem{Kind: shop.Unavailable, Message: "Try again."}
	}), "GET /", "")
	if h := got.Header(); got.Code != 503 || h.Get("Retry-After") == "" || h.Get("Cache-Control") != "no-store" || h.Get("ETag") != "" {
		t.Errorf("the refusal is %d %v", got.Code, h)
	}
}

func TestSomebodyWhoLeavesIsNoWarning(t *testing.T) {
	log := logged(t)
	ctx, leave := context.WithCancel(t.Context())
	broken := web.Handler(func(http.ResponseWriter, *http.Request) error {
		return &shop.Problem{Kind: shop.Unavailable, Message: "Try again.", Cause: errors.New("away")}
	})
	broken.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
	warned := log.Len()
	leave()
	for _, h := range []http.Handler{broken, web.Storefront(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/", nil))
	}
	if warned == 0 || log.Len() != warned {
		t.Errorf("the log is %s", log)
	}
}

func TestTheSameAnswerIsTheSameText(t *testing.T) {
	h := web.Handler(func(w http.ResponseWriter, _ *http.Request) error {
		return web.JSON(w, 200, map[string]int{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5})
	})
	for range 20 {
		if got := ask(h, "GET /", "").Body.String(); got != `{"a":1,"b":2,"c":3,"d":4,"e":5}` {
			t.Fatalf("the fields are in another order: %s", got)
		}
	}
}

func TestTheLogHasTheStatusThatWasSent(t *testing.T) {
	log := logged(t)
	ask(web.Observed(web.NewMetrics(), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints) // more is to come
		w.WriteHeader(http.StatusNotFound)
		w.WriteHeader(http.StatusOK) // too late
	})), "GET /", "")
	contains(t, log.String(), `"status":404`)
}

func TestAnAnswerOfTheShopIsNoPage(t *testing.T) {
	got := ask(web.Own(fine), "GET /", "").Header()
	for name, want := range map[string]string{
		"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
		"Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
	} {
		if got.Get(name) != want {
			t.Errorf("%s is %q", name, got.Get(name))
		}
	}
}

func TestABodyHasAtMost64Kilobytes(t *testing.T) {
	h := web.Own(web.Handler(func(_ http.ResponseWriter, r *http.Request) error { return web.Read(r, new(any)) }))
	for size, want := range map[int]int{64 << 10: 200, 64<<10 + 1: 413} {
		if got := ask(h, "POST /", `"`+strings.Repeat("x", size-2)+`"`); got.Code != want {
			t.Errorf("%d bytes: %d %s", size, got.Code, got.Body)
		}
	}
}

func TestTheLogHasTheRouteAndNeverTheAddress(t *testing.T) {
	log, metrics, mux := logged(t), web.NewMetrics(), http.NewServeMux()
	web.Mount(mux, "/api/", []web.Route{{Pattern: "GET /api/orders/{id}", Handler: func(w http.ResponseWriter, _ *http.Request) error {
		return web.JSON(w, 200, nil)
	}}})
	for _, address := range []string{"/api/orders/secret?a=secret", "/api/secret", "/secret"} {
		ask(web.Observed(metrics, mux), "GET "+address, "", "Cookie", "mushop=secret", "X-Request-Id", "r-1",
			"Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	}
	contains(t, log.String(), `"route":"/api/orders/{id}","method":"GET","status":200,`, `"route":"/api/","method":"GET","status":404,`,
		`"route":"none"`, `"request":"r-1","trace":"4bf92f3577b34da6a3ce929d0e0e4736"}`)
	if text := log.String() + ask(metrics, "GET /", "").Body.String(); strings.Contains(text, "secret") {
		t.Errorf("an address is in the log or in the metrics: %s", text)
	}
}

func TestMetricsCanBeRead(t *testing.T) {
	m := web.NewMetrics()
	m.Count("mushop_agent_calls_total", "operation", `an "odd" one`, "result", "ok")
	m.Observe(30*time.Millisecond, "route", "/api/cart", "method", "GET")
	m.Observe(3*time.Second, "route", "/api/cart", "method", "GET")
	text := ask(m, "GET /", "").Body.String()
	const cart = `mushop_request_duration_seconds_bucket{route="/api/cart",method="GET",le=`
	contains(t, text, cart+`"0.025"} 0`, cart+`"0.05"} 1`, cart+`"5"} 2`, cart+`"+Inf"} 2`, `operation="an \"odd\" one",result="ok"} 1`,
		`mushop_request_duration_seconds_sum{route="/api/cart",method="GET"} 3.03`)
	line := regexp.MustCompile(`^(# (HELP|TYPE) [a-z_]+ .+|[a-z_]+(\{[a-z]+="([^"\\]|\\.)*"(,[a-z]+="([^"\\]|\\.)*")*\})? [0-9.e+]+)\n$`)
	for l := range strings.Lines(text) {
		if !line.MatchString(l) {
			t.Errorf("this is no line for Prometheus: %q", l)
		}
	}
}

// slowReader reads the metrics, and while it does, a request is counted.
type slowReader struct {
	*httptest.ResponseRecorder
	count func()
}

func (r slowReader) Write(b []byte) (int, error) {
	counted := make(chan bool)
	go func() { r.count(); close(counted) }()
	select {
	case <-counted:
		return r.ResponseRecorder.Write(b)
	case <-time.After(time.Second):
		return 0, io.ErrShortWrite
	}
}

func TestASlowReaderOfTheMetricsHoldsUpNobody(t *testing.T) {
	m := web.NewMetrics()
	r := slowReader{httptest.NewRecorder(), func() { m.Count("mushop_requests_total") }}
	m.ServeHTTP(r, nil)
	contains(t, r.Body.String(), "go_goroutines")
}

func TestACallThatDoesNotExist(t *testing.T) {
	mux := http.NewServeMux()
	web.Mount(mux, "/api/", []web.Route{{Pattern: "GET /api/cart"}, {Pattern: "POST /api/cart"}})
	if got := ask(mux, "GET /api/carts", ""); got.Code != 404 || !strings.Contains(got.Body.String(), `"message"`) {
		t.Errorf("an unknown address gave %d %s", got.Code, got.Body)
	}
	if got := ask(mux, "PUT /api/cart", ""); got.Code != 405 || got.Header().Get("Allow") != "GET, POST" {
		t.Errorf("an unknown method gave %d %v", got.Code, got.Header())
	}
}

func TestOnlyOurOwnCookieCounts(t *testing.T) {
	visitors, w, r := web.NewVisitors([]byte("secret"), true), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)
	visitors.Write(w, web.Visitor{Cart: "p_1"}.SignIn("c_1"))
	cookie := w.Result().Cookies()[0]
	r.AddCookie(cookie)
	if got := visitors.Read(r); got.Cart != "p_1" || got.Customer != "c_1" || cookie.Name != "__Host-mushop" || !cookie.Secure {
		t.Errorf("with https the visitor %+v has the cookie %v", got, cookie)
	}
	if got := web.NewVisitors([]byte("another secret"), true).Read(r); got != (web.Visitor{}) {
		t.Errorf("a shop with another secret believes in %+v", got)
	}
	for _, value := range []string{"", "p_1", "p_1.c_1", "p_1.c_1.9.x.y"} {
		r := &http.Request{Header: http.Header{"Cookie": {cookie.Name + "=" + value}}}
		if got := visitors.Read(r); got != (web.Visitor{}) {
			t.Errorf("the cookie %q is %+v", value, got)
		}
	}
}
