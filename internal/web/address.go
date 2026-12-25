package web

import (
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
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			shop := err == nil && (isLocal(u.Host) || a.Set != nil && u.Scheme == a.Set.Scheme && u.Host == a.Set.Host)
			if !shop {
				Refuse(w, http.StatusForbidden, "This request came from a page that is not the shop's. If it is, set MUSHOP_PUBLIC_URL to its address.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isLocal(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	return slices.Contains([]string{"localhost", "127.0.0.1", "::1", "[::1]"}, name)
}
