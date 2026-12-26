package page

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/web"
)

// part is one of the four parts of the shop, and who answers for it.
type part struct {
	Name, Does string
	Service    bool
	Silent     bool // it is a service, and it does not answer
	ask        func() error
}

// start shows the start page. A program that does not ask for HTML, like curl,
// gets the same as text.
func (p *Pages) start(w http.ResponseWriter, r *http.Request) error {
	address, known := p.Address.Of(r)
	data := struct {
		*Pages
		Title, Address string
		Parts          []part
		Helper         bool
	}{p, "A demo shop for cats", address, p.state(r.Context()), known && p.Chat != ""} // at any other address it would refuse every question
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		if !known && p.Chat != "" {
			web.NoChat(r, address)
		}
		return show(w, http.StatusOK, "start", data)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	return plain.ExecuteTemplate(w, "plain", data)
}

// state returns the four parts. What the services have said counts for two
// seconds, so a page that is opened again and again is no work for them.
func (p *Pages) state(ctx context.Context) []part {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.asked) >= 2*time.Second {
		p.parts, p.asked = p.ask(ctx), time.Now()
	}
	return p.parts
}

// ask finds out which services are there. All are asked at once and have one
// second. Any answer will do, also that there is no such order.
func (p *Pages) ask(ctx context.Context) []part {
	// Other visitors get the result too, so it must not depend on whether this
	// one still waits.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	parts := []part{
		{Name: "catalogue", Does: "products and pictures", ask: func() error { _, err := p.Shop.Catalogue.Lookup(ctx, nil); return err }},
		{Name: "cart", Does: "carts and lists", ask: func() error { _, err := p.Shop.Carts.Cart(ctx, "p_status"); return err }},
		{Name: "customer", Does: "sign-in, address and card", ask: func() error { _, err := p.Shop.Customers.Customer(ctx, "c_status"); return err }},
		{Name: "order", Does: "payment and delivery", ask: func() error { _, err := p.Shop.Orders.Order(ctx, "status"); return err }},
	}
	type answer struct {
		part   int
		silent bool
	}
	answers := make(chan answer, len(parts))
	for i, part := range parts {
		if !slices.Contains(p.Services, part.Name) {
			continue
		}
		parts[i].Service, parts[i].Silent = true, true
		go func() {
			answers <- answer{i, shop.KindOf(part.ask()) == shop.Unavailable || ctx.Err() != nil}
		}()
	}
	for range p.Services {
		select {
		case a := <-answers:
			parts[a.part].Silent = a.silent
		case <-ctx.Done():
			return parts
		}
	}
	return parts
}
