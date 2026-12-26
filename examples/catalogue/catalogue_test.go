package catalogue_test

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
)

func TestTheseProductsFitTheShop(t *testing.T) {
	menu := map[string]bool{} // our own products are in every category that the storefront knows
	var own []string
	page, _ := sample.NewCatalogue().Search(t.Context(), shop.Query{})
	for _, p := range page.Products {
		own = append(own, p.ID)
		for _, name := range p.Categories {
			menu[name] = false
		}
	}
	c, err := sample.OpenCatalogue(os.DirFS("."))
	if err != nil {
		t.Fatal(err)
	}
	page, err = c.Search(t.Context(), shop.Query{})
	if err != nil {
		t.Fatal(err)
	}
	mounted, err := os.ReadFile("kustomization.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range page.Products {
		if slices.Contains(own, p.ID) {
			t.Errorf("%s is in the sample data as well, so nobody would see who answers", p.ID)
		}
		if p.Brand == "" || p.Description == "" || p.Price == 0 || len(p.Images) == 0 {
			t.Errorf("something is missing: %+v", p)
		}
		for _, name := range p.Categories {
			if _, known := menu[name]; !known {
				t.Errorf("%s: no menu has the category %q", p.ID, name)
			}
			menu[name] = true
		}
		for _, name := range p.Images {
			if !strings.Contains(string(mounted), "- images/"+name+"\n") {
				t.Errorf("%s is missing in kustomization.yaml", name)
			}
			i, err := c.Image(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(i.Body)
			i.Body.Close()
			if !strings.HasPrefix(string(data), "<svg") || !strings.Contains(string(data), `aria-label="`+p.Title+`"`) || strings.Contains(string(data), "<script") {
				t.Errorf("%s is no drawing of %s", name, p.Title)
			}
		}
	}
	for name, used := range menu {
		if !used {
			t.Errorf("the menu %q is empty", name)
		}
	}
}
