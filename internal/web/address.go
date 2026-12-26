package web

import (
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
)

// Address is where people reach the shop. Links for them are built from it.
type Address struct {
	Set *url.URL // from the settings, nil if nobody has said it
}

// Of returns the address without a slash at the end, for whoever sent r.
//
// If it was not set, only somebody on this machine gets one. The name in any
// other request can be one that no person can open, like the name of a service
// in a cluster.
func (a Address) Of(r *http.Request) (address string, known bool) {
	if a.Set != nil {
		return a.Set.Scheme + "://" + a.Set.Host, true
	}
	return "http://" + r.Host, isLocal(r.Host)
}

// KnownOrigin refuses what a web page sends, unless it is a page of the shop.
//
// Agents are no web pages, so they send no Origin and are not affected. The rule
// is against a page that points its own name at this machine: for a browser it
// is then the same site.
func (a Address) KnownOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !a.isShop(origin) {
			slog.WarnContext(r.Context(), "a page that is not the shop's was refused. If it is, set MUSHOP_PUBLIC_URL to its address", "page", origin[:min(200, len(origin))])
			Refuse(w, http.StatusForbidden, "This request came from a page that is not the shop's. If it is, set MUSHOP_PUBLIC_URL to its address.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// KnownPage reports whether KnownOrigin lets the page pass that has sent r. A
// browser sends no Origin with a request that only reads, but it says from where
// it comes.
func (a Address) KnownPage(r *http.Request) bool {
	page, known := a.Of(r)
	if from := r.Referer(); from != "" {
		known = a.isShop(from)
		if u, err := url.Parse(from); err == nil {
			page = u.Scheme + "://" + u.Host // what somebody has read there is not for the log
		}
	}
	if !known {
		NoChat(r, page)
	}
	return known
}

// NoChat tells whoever runs the shop why there is no chat at this address.
func NoChat(r *http.Request, page string) {
	slog.WarnContext(r.Context(), "a page that is not the shop's has no chat. If it is, set MUSHOP_PUBLIC_URL to its address", "page", page[:min(200, len(page))])
}

// isShop reports whether an address is one of the shop.
func (a Address) isShop(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (isLocal(u.Host) || a.Set != nil && u.Scheme == a.Set.Scheme && u.Host == a.Set.Host)
}

func isLocal(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	return slices.Contains([]string{"localhost", "127.0.0.1", "::1", "[::1]"}, name)
}
