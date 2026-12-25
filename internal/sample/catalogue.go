package sample

import (
	"cmp"
	"context"
	"embed"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/junior/mushop-api/internal/shop"
)

//go:embed products.json images
var files embed.FS

// Catalogue is a fixed list of products.
type Catalogue struct {
	products []shop.Product
	folder   fs.FS // has the pictures
}

// NewCatalogue returns the products that are built into the program.
func NewCatalogue() *Catalogue {
	c, err := OpenCatalogue(files)
	if err != nil {
		panic(err)
	}
	return c
}

// OpenCatalogue reads other products from a folder that has the same form as
// ours: a file products.json, and the pictures in a folder images.
func OpenCatalogue(folder fs.FS) (*Catalogue, error) {
	data, err := fs.ReadFile(folder, "products.json")
	if err != nil {
		return nil, err
	}
	c := &Catalogue{folder: folder}
	if err := json.Unmarshal(data, &c.products, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("products.json: %w", err)
	}
	known := map[string]bool{}
	for _, p := range c.products {
		if !shop.ValidID(p.ID) || p.Title == "" || p.Price < 0 || p.Stock < 0 || known[p.ID] {
			return nil, fmt.Errorf("products.json: product %q needs an id of its own that fits into an address, a title, and no price or stock below 0", p.ID)
		}
		known[p.ID] = true
		for _, name := range p.Images {
			if _, err := fs.Stat(folder, "images/"+name); err != nil {
				return nil, fmt.Errorf("the picture of product %s: %w", p.ID, err)
			}
			if !shop.ValidID(name) || shop.PictureType(name) == "" {
				return nil, fmt.Errorf("the picture %q needs a name that fits into an address and ends in .svg, .png, .jpg, .jpeg, .webp or .avif", name)
			}
		}
	}
	return c, nil
}

// Lookup returns the products with these ids.
func (c *Catalogue) Lookup(_ context.Context, ids []string) ([]shop.Product, error) {
	var found []shop.Product
	for _, p := range c.products {
		if slices.Contains(ids, p.ID) {
			found = append(found, p)
		}
	}
	return found, nil
}

// Search finds products by simple words. A service can do better.
func (c *Catalogue) Search(_ context.Context, s shop.Query) (shop.Page, error) {
	type hit struct {
		product shop.Product
		score   int
	}
	var hits []hit
	words := wanted(s.Words)
	for _, p := range c.products {
		score := rank(p, words)
		if len(words) > 0 && score == 0 ||
			p.Price < s.Min || s.Max != nil && p.Price > *s.Max ||
			len(s.Categories) > 0 && !slices.ContainsFunc(s.Categories, func(want string) bool {
				return slices.ContainsFunc(p.Categories, func(have string) bool { return strings.EqualFold(have, want) })
			}) {
			continue
		}
		hits = append(hits, hit{p, score})
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })

	page := shop.Page{Total: len(hits), Products: []shop.Product{}}
	from := 0
	if s.Cursor != "" {
		n, err := strconv.Atoi(s.Cursor)
		if err != nil || n < 0 {
			return shop.Page{}, &shop.Problem{Kind: shop.Invalid, Message: "This cursor is not one of ours. Start with the first page."}
		}
		from = min(n, len(hits))
	}
	to := len(hits)
	if s.Limit > 0 && from+s.Limit < to {
		to = from + s.Limit
		page.Next = strconv.Itoa(to)
	}
	for _, h := range hits[from:to] {
		page.Products = append(page.Products, h.product)
	}
	return page, nil
}

// Words that say nothing in a shop for cats.
var filler = []string{"a", "an", "and", "any", "are", "cat", "cats", "do", "for", "from", "have", "i", "in", "is", "it", "me", "my", "of", "on", "or", "some", "something", "that", "the", "to", "too", "with", "you"}

// wanted returns the words that say something, without the ending of a plural.
func wanted(text string) []string {
	found := slices.DeleteFunc(shop.Words(text), func(w string) bool { return slices.Contains(filler, w) })
	for i, w := range found {
		switch {
		case strings.HasSuffix(w, "xes"), strings.HasSuffix(w, "shes"), strings.HasSuffix(w, "ches"):
			found[i] = strings.TrimSuffix(w, "es")
		case len(w) > 3:
			found[i] = strings.TrimSuffix(w, "s")
		}
	}
	return found
}

// rank says how well a product fits: the title counts more than the category,
// and the category more than the text. A word fits if one there begins with it,
// so "brush" finds brushes, and "eat" finds neither meat nor treats.
func rank(p shop.Product, wanted []string) int {
	places := []struct {
		text   string
		weight int
	}{
		{p.Title + " " + p.ID, 4},
		{strings.Join(p.Categories, " "), 3},
		{p.Brand, 2},
		{p.Description + " " + p.Size + " " + p.Colors, 1},
	}
	score := 0
	for _, place := range places {
		have := shop.Words(place.text)
		for _, w := range wanted {
			if slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) }) {
				score += place.weight
			}
		}
	}
	return score
}

// Image returns one of the drawings.
func (c *Catalogue) Image(_ context.Context, name string) (shop.Image, error) {
	f, err := c.folder.Open("images/" + name)
	if err != nil {
		return shop.Image{}, &shop.Problem{Kind: shop.NotFound, Message: "There is no such picture."}
	}
	info, err := f.Stat()
	if err != nil {
		return shop.Image{}, err
	}
	return shop.Image{Size: info.Size(), Body: f}, nil
}
