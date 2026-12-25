package web

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/junior/mushop-api/internal/trace"
)

// Observed logs and counts every request.
//
// A log line has the pattern of the route and never the address, because an
// address can hold the id of a cart or an order.
func Observed(m *Metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, ids := time.Now(), trace.From(r)
		r = r.WithContext(trace.With(r.Context(), ids))
		w.Header().Set("X-Request-Id", ids.Request)
		out := &recorder{ResponseWriter: w}
		defer func() {
			crash := recover()
			if crash != nil && crash != http.ErrAbortHandler {
				slog.ErrorContext(r.Context(), "the program made a mistake", "error", crash, "stack", string(debug.Stack()))
				if out.status == 0 {
					Refuse(out, http.StatusInternalServerError, "Something went wrong in the shop. Try again.")
					crash = nil
				}
			}
			method, route, _ := strings.Cut(r.Pattern, " ")
			if route == "" { // a pattern for every method
				route, method = cmp.Or(r.Pattern, "none"), "any"
			}
			status, took := cmp.Or(out.status, http.StatusOK), time.Since(start)
			m.Count("mushop_requests_total", "route", route, "method", method, "status", strconv.Itoa(status))
			m.Observe(took, "route", route, "method", method)
			slog.InfoContext(r.Context(), "request", "route", route, "method", r.Method, "status", status, "ms", float64(took.Microseconds())/1000)
			if crash != nil {
				panic(http.ErrAbortHandler) // only a broken connection says that the rest is missing
			}
		}()
		next.ServeHTTP(out, r)
	})
}

// recorder remembers the status of an answer.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 && code >= 200 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// maxBody is the size of the largest request that the shop reads.
const maxBody = 64 << 10

// Own is for the answers of the shop itself, not for the pages of the
// storefront. Nobody may keep such an answer unless it says so, a browser never
// treats it as a page, and no request is larger than the shop needs.
func Own(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

// SameSite refuses changes that a page on another site sends with the
// visitor's cookie. A program without a browser is not affected.
func SameSite(public *url.URL, next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	if public != nil {
		// A proxy in front may change the Host header.
		if err := protection.AddTrustedOrigin(public.Scheme + "://" + public.Host); err != nil {
			panic(err)
		}
	}
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		Refuse(w, http.StatusForbidden, "This request came from another site. Open the shop itself.")
	}))
	return protection.Handler(next)
}

// Mount adds routes to a mux, and an answer for everything else below prefix.
// If only the method is wrong, that answer says which ones there are.
func Mount(mux *http.ServeMux, prefix string, routes []Route) {
	for _, route := range routes {
		mux.Handle(route.Pattern, route.Handler)
	}
	mux.HandleFunc(prefix, func(w http.ResponseWriter, r *http.Request) {
		var allowed []string
		for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
			if _, pattern := mux.Handler(&http.Request{Method: method, URL: r.URL, Host: r.Host}); pattern != prefix {
				allowed = append(allowed, method)
			}
		}
		if len(allowed) > 0 {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
			Refuse(w, http.StatusMethodNotAllowed, "This call takes "+strings.Join(allowed, " or ")+".")
			return
		}
		Refuse(w, http.StatusNotFound, "There is no such call.")
	})
}

// Storefront passes everything that is not a call of the shop on to the web
// server with the pages. That server has no business with the visitor's cookie.
func Storefront(target *url.URL) http.Handler {
	const mark = "X-Mushop"
	self := rand.Text() // on the calls of this copy, to know them if they come back
	proxy := &httputil.ReverseProxy{
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.SetXForwarded()
			for _, name := range []string{"Cookie", "Authorization", "Upgrade", "Connection"} {
				p.Out.Header.Del(name)
			}
			p.Out.Header.Add(mark, self)
			trace.Send(p.In.Context(), p.Out.Header)
		},
		ModifyResponse: func(r *http.Response) error {
			r.Header.Del("Set-Cookie")
			// It may send people to its own address, which only the shop can reach.
			if to, err := r.Location(); err == nil && to.Hostname() == target.Hostname() {
				r.Header.Set("Location", strings.TrimPrefix(to.RequestURI(), target.EscapedPath()))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) { // that somebody has left says nothing about the pages
				slog.WarnContext(r.Context(), "the storefront does not answer", "error", Reason(err))
			}
			w.Header().Set("Retry-After", "5")
			http.Error(w, "The pages of the shop cannot be reached at the moment.", http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "A page can only be read.", http.StatusMethodNotAllowed)
			return
		}
		if strings.Contains(strings.Join(r.Header.Values(mark), " "), self) { // or the shop would ask itself until the memory is full
			http.Error(w, "MUSHOP_STOREFRONT leads back to the shop. It has to be the web server with the pages.", http.StatusLoopDetected)
			return
		}
		// Less than the 30 seconds of the shop, so that there is time to say it.
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		proxy.ServeHTTP(w, r.WithContext(ctx))
	})
}
