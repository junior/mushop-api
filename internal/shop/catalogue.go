package shop

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var idForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidID tells whether an id has the form that all ids of the shop have. One
// from outside becomes part of an address when a service answers, so no other
// form gets any further, whichever door it came through.
func ValidID(id string) bool { return idForm.MatchString(id) }

// Words returns the words of a text in lower case. So the search and the helper
// read a question in the same way. Vowel signs belong to a word, but not the
// signs that only change how an emoji looks. An apostrophe goes, so that cat's
// is one word, and so do the accents that people type in its place.
func Words(text string) []string {
	text = strings.NewReplacer("'", "", "\u2019", "", "\u00b4", "", "`", "").Replace(strings.ToLower(text))
	return strings.FieldsFunc(text, func(r rune) bool {
		part := unicode.In(r, unicode.L, unicode.Mn, unicode.Mc, unicode.Nd) && !unicode.Is(unicode.Variation_Selector, r)
		return !part && r != '-'
	})
}

// Search returns the products that match.
func (s *Shop) Search(ctx context.Context, q Query) (Page, error) {
	// All of this becomes part of an address when a service answers.
	if len(q.Words+q.Cursor+strings.Join(q.Categories, "&category=")) > 4000 {
		return Page{}, problem(Invalid, "This search is too long. Use fewer words and categories.")
	}
	return s.Catalogue.Search(ctx, q)
}

// Lookup returns the products with these ids. An id that does not exist is left
// out, and so is a product that nobody asked for.
func (s *Shop) Lookup(ctx context.Context, ids []string) ([]Product, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !ValidID(id) })
	if len(ids) == 0 {
		return nil, nil
	}
	products, err := s.Catalogue.Lookup(ctx, ids)
	return slices.DeleteFunc(products, func(p Product) bool { return !slices.Contains(ids, p.ID) }), err
}

// The pictures that the shop shows.
var pictures = map[string]string{
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".avif": "image/avif",
}

// PictureType tells the type of a picture by its name. It is empty for a name
// that the shop does not take.
func PictureType(name string) string { return pictures[strings.ToLower(path.Ext(name))] }

// Image returns a picture of a product.
func (s *Shop) Image(ctx context.Context, name string) (Image, error) {
	if !ValidID(name) || PictureType(name) == "" {
		return Image{}, problem(NotFound, "There is no such picture.")
	}
	return s.Catalogue.Image(ctx, name)
}

// Product returns one product.
func (s *Shop) Product(ctx context.Context, id string) (Product, error) {
	products, err := s.Lookup(ctx, []string{id})
	if err != nil {
		return Product{}, err
	}
	if len(products) == 0 {
		return Product{}, problem(NotFound, "There is no such product.")
	}
	return products[0], nil
}
