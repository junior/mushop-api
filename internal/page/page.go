// Package page draws the two pages that belong to the program itself: the start
// page, and the list that an agent has put together for a person. Everything
// else that people see comes from the storefront.
//
// The pages need nothing from elsewhere, no font, no picture and no library.
package page

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"sync"
	text "text/template"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// Pages are the two pages that the program draws itself.
type Pages struct {
	Shop       *shop.Shop
	Visitors   *web.Visitors
	Address    web.Address
	Guest      *shop.Login // the sample customer, nil if a service knows the customers
	Services   []string    // the parts that a service answers
	Storefront bool        // whether the pages of the storefront are there
	Chat       string      // who answers as the helper: "rules", "agent", or "" for nobody

	mu    sync.Mutex // held while the services are asked
	parts []part     // what they said
	asked time.Time
}

// Routes returns the addresses of the pages.
func (p *Pages) Routes() []web.Route {
	return []web.Route{
		{Pattern: "GET /api/{$}", Handler: p.start},
		{Pattern: "GET /api/checkout/{id}", Handler: p.list},
		{Pattern: "POST /api/checkout/{id}", Handler: p.take},
	}
}

var (
	//go:embed page.html
	markup string
	//go:embed page.css
	style string
	//go:embed talk.js
	talk string
	//go:embed page.js
	helper string

	script = talk + helper
)

var functions = template.FuncMap{
	"style":   func() template.CSS { return template.CSS(style) },
	"script":  func() template.JS { return template.JS(script) },
	"picture": picture,
}

// The start page as plain text is in the same file, so that both say the same.
// It must not be escaped like HTML.
var (
	pages = template.Must(template.New("").Funcs(functions).Parse(markup))
	plain = text.Must(text.New("").Funcs(functions).Parse(markup))
)

// policy allows this one style and this one script, by their hashes, and
// nothing from another place.
var policy = "default-src 'none'; img-src 'self'; style-src " + hash(style) + "; script-src " + hash(script) +
	"; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

func hash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// picture returns the address of the main picture of a product, or nothing.
func picture(p shop.Product) string {
	if len(p.Images) == 0 {
		return ""
	}
	return "/api/catalogue/images/" + url.PathEscape(p.Images[0])
}

// show sends a page. Its headers take the place of those for the rest of /api,
// which allow neither a style nor a script.
func show(w http.ResponseWriter, status int, name string, data any) error {
	var page bytes.Buffer
	if err := pages.ExecuteTemplate(&page, name, data); err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", policy)
	// With "no-referrer" a browser does not say where a button was pressed, and
	// without https the shop would then refuse its own page.
	h.Set("Referrer-Policy", "strict-origin")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	page.WriteTo(w) // this fails only if the visitor is gone
	return nil
}
