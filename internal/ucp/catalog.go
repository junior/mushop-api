package ucp

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/junior/mushop-api/internal/shop"
)

// most is how many products there are in one answer.
const most = 50

// product is a product in the form of UCP. There, everything that can be bought
// is a variant of a product. The products of this shop have one each, with the
// same id.
type product struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description text       `json:"description"`
	URL         string     `json:"url,omitzero"`
	Categories  []category `json:"categories"`
	Media       []media    `json:"media"`
	Prices      prices     `json:"price_range"`
	Variants    []variant  `json:"variants"`
}

type variant struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Description  text         `json:"description"`
	Price        price        `json:"price"`
	Availability availability `json:"availability"`
	Inputs       []input      `json:"inputs,omitempty"`
}

type text struct {
	Plain string `json:"plain"`
}

type category struct {
	Value string `json:"value"`
}

type media struct {
	Type string `json:"type"`
	URL  string `json:"url"`
	Alt  string `json:"alt_text"`
}

type prices struct {
	Min price `json:"min"`
	Max price `json:"max"`
}

type price struct {
	Amount   shop.Cents `json:"amount"`
	Currency string     `json:"currency"`
}

type availability struct {
	Available bool   `json:"available"`
	Status    string `json:"status"`
}

// input says which of the ids in a call has led to a variant.
type input struct {
	ID    string `json:"id"`
	Match string `json:"match"`
}

func (d *Door) describe(c call, p shop.Product) product {
	cost := price{p.Price, shop.Currency}
	stock := availability{true, "in_stock"}
	if p.Stock == 0 {
		stock = availability{false, "out_of_stock"}
	}
	var details []string
	for _, detail := range []struct{ name, value string }{{"Brand", p.Brand}, {"Size", p.Size}, {"Weight", p.Weight}, {"Colors", p.Colors}} {
		if detail.value != "" {
			details = append(details, detail.name+": "+detail.value)
		}
	}
	if p.Colors != "" {
		details = append(details, "The color cannot be chosen")
	}
	out := product{
		ID: p.ID, Title: p.Title, Description: text{p.Description}, Prices: prices{cost, cost},
		Variants: []variant{{ID: p.ID, Title: p.Title, Description: text{strings.Join(details, ". ")}, Price: cost, Availability: stock}},
	}
	for _, name := range p.Categories {
		out.Categories = append(out.Categories, category{name})
	}
	for _, name := range p.Images {
		out.Media = append(out.Media, media{"image", c.shop + "/api/catalogue/images/" + url.PathEscape(name), p.Title})
	}
	if d.storefront {
		out.URL = c.shop + "/product.html?id=" + url.QueryEscape(p.ID)
	}
	return out
}

func (d *Door) search(ctx context.Context, c call) (any, error) {
	var ask struct {
		Query   string `json:"query"`
		Context struct {
			Currency string `json:"currency"`
		} `json:"context"`
		Filters struct {
			Categories []string `json:"categories"`
			Price      struct {
				Min   shop.Cents     `json:"min"`
				Max   *shop.Cents    `json:"max"`
				Other jsontext.Value `json:",embed"`
			} `json:"price"`
			Other jsontext.Value `json:",embed"`
		} `json:"filters"`
		Pagination struct {
			Cursor string `json:"cursor"`
			Limit  int    `json:"limit"`
		} `json:"pagination"`
	}
	if err := read(c.body, &ask); err != nil {
		return nil, err
	}
	filters, limit := ask.Filters, cmp.Or(ask.Pagination.Limit, 10)
	switch {
	case filters.Other != nil || filters.Price.Other != nil: // without a word about it, the agent would show too much
		return nil, invalid(`This shop has only these filters: {"categories": ["Brushes"], "price": {"min": 100, "max": 1500}}. The prices are in US cents.`)
	case strings.TrimSpace(ask.Query) == "" && len(filters.Categories) == 0 && filters.Price.Min == 0 && filters.Price.Max == nil:
		return nil, invalid("Say what you look for: a query, a category or a price.")
	case (filters.Price.Min != 0 || filters.Price.Max != nil) && cmp.Or(ask.Context.Currency, shop.Currency) != shop.Currency:
		return nil, invalid("The prices of this shop are in US dollars. Send a filter for them in US cents, with USD as context.currency.")
	case limit < 1:
		return nil, invalid("The limit must be 1 or more.")
	}
	page, err := d.shop.Search(ctx, shop.Query{
		Words: ask.Query, Categories: filters.Categories, Min: filters.Price.Min, Max: filters.Price.Max,
		Limit: min(limit, most), Cursor: ask.Pagination.Cursor,
	})
	if err != nil {
		return nil, err
	}
	type pagination struct {
		More   bool   `json:"has_next_page"`
		Cursor string `json:"cursor,omitzero"`
		Total  int    `json:"total_count"`
	}
	var out struct {
		UCP        header     `json:"ucp"`
		Products   []product  `json:"products"`
		Pagination pagination `json:"pagination"`
		Messages   []message  `json:"messages,omitempty"`
	}
	out.UCP = used("catalog.search")
	out.Pagination = pagination{page.Next != "", page.Next, page.Total}
	for _, p := range page.Products {
		out.Products = append(out.Products, d.describe(c, p))
	}
	if page.Total == 0 {
		hint, err := d.hint(ctx)
		if err != nil {
			return nil, err
		}
		out.Messages = []message{hint}
	}
	return out, nil
}

// hint helps an agent that has found nothing with its next search.
func (d *Door) hint(ctx context.Context) (message, error) {
	some, err := d.shop.Search(ctx, shop.Query{Limit: most})
	if err != nil {
		return message{}, err
	}
	var names []string
	for _, p := range some.Products {
		names = append(names, p.Categories...)
	}
	slices.Sort(names)
	return message{
		Type: "info", Code: "nothing_found",
		Text: "No product fits. Prices are in US cents. There are products in these categories: " + strings.Join(slices.Compact(names), ", "),
	}, nil
}

func (d *Door) lookup(ctx context.Context, c call) (any, error) {
	var ask struct {
		IDs []string `json:"ids"`
	}
	if err := read(c.body, &ask); err != nil {
		return nil, err
	}
	if len(ask.IDs) == 0 {
		return nil, invalid("Send the ids of the products as a list in ids.")
	}
	if len(ask.IDs) > most {
		return nil, &refusal{status: http.StatusBadRequest, Code: "request_too_large", Text: fmt.Sprintf("Send at most %d ids in one call.", most)}
	}
	products, err := d.shop.Lookup(ctx, ask.IDs)
	if err != nil {
		return nil, err
	}
	var out struct {
		UCP      header    `json:"ucp"`
		Products []product `json:"products"`
		Messages []message `json:"messages,omitempty"`
	}
	out.UCP = used("catalog.lookup")
	for _, p := range products {
		found := d.describe(c, p)
		found.Variants[0].Inputs = []input{{p.ID, "exact"}}
		out.Products = append(out.Products, found)
	}
	for _, id := range slices.Compact(slices.Sorted(slices.Values(ask.IDs))) {
		if !slices.ContainsFunc(products, func(p shop.Product) bool { return p.ID == id }) {
			out.Messages = append(out.Messages, message{Type: "info", Code: "not_found", Text: id})
		}
	}
	return out, nil
}

func (d *Door) product(ctx context.Context, c call) (any, error) {
	var ask struct {
		ID string `json:"id"`
	}
	if err := read(c.body, &ask); err != nil {
		return nil, err
	}
	if ask.ID == "" {
		return nil, invalid("Send the id of the product as id.")
	}
	products, err := d.shop.Lookup(ctx, []string{ask.ID})
	if err != nil {
		return nil, err
	}
	if len(products) == 0 {
		return nil, nothing{"not_found", "There is no product with this id. Search the catalog for it."}
	}
	return struct {
		UCP     header  `json:"ucp"`
		Product product `json:"product"`
	}{used("catalog.lookup"), d.describe(c, products[0])}, nil
}
