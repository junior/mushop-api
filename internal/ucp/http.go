package ucp

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"regexp"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// guestPath is where the profile for all agents stands.
const guestPath = "/api/ucp/guest-profile.json"

// Routes returns the two profiles, the calls over HTTP and the address for MCP.
func (d *Door) Routes() []web.Route {
	routes := []web.Route{
		{Pattern: "GET /.well-known/ucp", Handler: func(w http.ResponseWriter, r *http.Request) error {
			address, _ := d.address.Of(r)
			return serveProfile(w, r, address)
		}},
		{Pattern: "GET " + guestPath, Handler: func(w http.ResponseWriter, r *http.Request) error {
			return serveProfile(w, r, "")
		}},
		{Pattern: "POST /api/ucp/mcp", Handler: d.mcp},
	}
	for _, op := range operations {
		routes = append(routes, web.Route{Pattern: op.route, Handler: func(w http.ResponseWriter, r *http.Request) error { return d.http(w, r, op) }})
	}
	for i, route := range routes {
		routes[i].Handler = func(w http.ResponseWriter, r *http.Request) error {
			if r.URL.RawPath != "" {
				// A letter is written like %75. A gateway in front of the shop may
				// have a rule for this address, and would not recognize it.
				return &shop.Problem{Kind: shop.NotFound, Message: "There is no such call."}
			}
			return route.Handler(w, r)
		}
	}
	return routes
}

// agentProfile finds the address in a header like UCP-Agent: profile="https://...".
var agentProfile = regexp.MustCompile(`(?:^|,)\s*profile="([^"]*)"`)

func (d *Door) http(w http.ResponseWriter, r *http.Request, op operation) error {
	body, err := web.Body(r)
	var a answer
	if err == nil {
		c := call{protocol: "http", key: r.Header.Get("Idempotency-Key"), id: r.PathValue("id"), body: body}
		c.shop, c.known = d.address.Of(r)
		if found := agentProfile.FindStringSubmatch(r.Header.Get("UCP-Agent")); found != nil {
			c.profile = found[1]
		}
		a, err = d.run(r.Context(), op, c)
	}
	if err != nil {
		no := refused(w, r, err)
		return web.JSON(w, no.status, no)
	}
	return web.JSON(w, a.status, a.body)
}

// serveProfile answers with the profile of the shop at an address, or with the
// one for agents if there is no address.
func serveProfile(w http.ResponseWriter, r *http.Request, address string) error {
	data, err := profile(address)
	if err != nil {
		return err
	}
	web.ForAll(w, r, "public, max-age=3600", data)
	return nil
}

// profile describes the shop, or the agents, as UCP demands it: which version,
// which capabilities, and where a shop can be called.
func profile(address string) (jsontext.Value, error) {
	type entry struct {
		Version   string `json:"version"`
		Transport string `json:"transport,omitzero"`
		Endpoint  string `json:"endpoint,omitzero"`
		Spec      string `json:"spec"`
		Schema    string `json:"schema"`
	}
	const documents = "https://ucp.dev/" + release
	service := func(transport, path, schema string) entry {
		e := entry{Version: release, Transport: transport, Spec: documents + "/specification/overview", Schema: documents + "/services/shopping/" + schema}
		if address != "" {
			e.Endpoint = address + path
		}
		return e
	}
	capability := func(spec, schema string) []entry {
		return []entry{{Version: release, Spec: documents + "/specification/shopping/" + spec, Schema: documents + "/schemas/shopping/" + schema}}
	}
	return json.Marshal(map[string]any{"ucp": map[string]any{
		"version": release,
		"services": map[string]any{"dev.ucp.shopping": []entry{
			service("rest", "/api/ucp", "rest.openapi.json"),
			service("mcp", "/api/ucp/mcp", "mcp.openrpc.json"),
		}},
		"capabilities": map[string]any{
			"dev.ucp.shopping.catalog.search": capability("catalog/search", "catalog_search.json"),
			"dev.ucp.shopping.catalog.lookup": capability("catalog/lookup", "catalog_lookup.json"),
			"dev.ucp.shopping.checkout":       capability("checkout", "checkout.json"),
		},
		"payment_handlers": struct{}{},
	}}, json.Deterministic(true), jsontext.WithIndent("  "))
}
