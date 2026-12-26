package sample_test

import (
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
)

// The storefront shows these in its departments.
var categories = []string{
	"Auto Feeders", "Bowls", "Brushes", "Cleaning Supplies", "Deodorizers", "Dry Food", "Food Pouches", "Grooming Tools",
	"Limited Diet", "Litter Accessories", "Litter Boxes", "Placemats", "Shampoos and Conditioners", "Storage", "Wet Food",
}

func find(t *testing.T, s shop.Query) shop.Page {
	t.Helper()
	page, err := sample.NewCatalogue().Search(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestProductsAreComplete(t *testing.T) {
	c, seen, used := sample.NewCatalogue(), map[string]bool{}, map[string]bool{}
	for _, p := range find(t, shop.Query{}).Products {
		if p.ID == "" || seen[p.ID] || p.Title == "" || p.Brand == "" || p.Description == "" || p.Price <= 0 || p.Stock < 0 || len(p.Categories) == 0 || len(p.Images) == 0 {
			t.Errorf("something is missing or used twice: %+v", p)
		}
		seen[p.ID] = true
		for _, name := range p.Categories {
			if !slices.Contains(categories, name) {
				t.Errorf("%s: no menu has the category %q", p.ID, name)
			}
			used[name] = true
		}
		for _, name := range p.Images {
			i, err := c.Image(t.Context(), name)
			if err != nil {
				t.Errorf("%s: %s: %v", p.ID, name, err)
				continue
			}
			data, _ := io.ReadAll(i.Body)
			i.Body.Close()
			if int64(len(data)) != i.Size || !strings.HasPrefix(string(data), "<svg") || strings.Contains(string(data), "<script") {
				t.Errorf("%s: %s is no drawing, or it has %d of %d bytes", p.ID, name, len(data), i.Size)
			}
		}
	}
	for _, name := range categories {
		if !used[name] {
			t.Errorf("no product is in the category %q", name)
		}
	}
}

func TestSearchFindsWhatPeopleType(t *testing.T) {
	for words, want := range map[string]string{
		"litter box":              "Litter Boxes",
		"I need litter boxes":     "Litter Boxes",
		"brushes for my cat":      "Brushes",
		"a bowl":                  "Bowls",
		"automatic feeder, timer": "Auto Feeders",
		"SHAMPOO":                 "Shampoos and Conditioners",
	} {
		page := find(t, shop.Query{Words: words})
		if len(page.Products) == 0 || !slices.Contains(page.Products[0].Categories, want) {
			t.Errorf("%q: the best match is not in %s: %+v", words, want, page.Products[:min(1, len(page.Products))])
		}
	}
	for words, want := range map[string]string{
		"eats too fast":    "Slow Snack Puzzle Bowl",
		"slicker":          "Long Coat Slicker",
		"MU-161":           "Fishbone Placemat",
		"clip":             "Easy Grip Nail Clipper",
		"automatic feeder": "Sunrise Timer Feeder",
		"\u201cclip\u201d": "Easy Grip Nail Clipper", // as a phone writes quotes
		"cat's clip":       "Easy Grip Nail Clipper",
		"cat\u2019s clip":  "Easy Grip Nail Clipper",
	} {
		if page := find(t, shop.Query{Words: words}); page.Total != 1 || page.Products[0].Title != want {
			t.Errorf("%q finds %d products, the first is %+v", words, page.Total, page.Products[:min(1, len(page.Products))])
		}
	}
	for many, one := range map[string]string{"boxes": "box", "brushes": "brush", "combs": "comb"} {
		if a, b := find(t, shop.Query{Words: many}).Total, find(t, shop.Query{Words: one}).Total; a != b || a == 0 {
			t.Errorf("%q finds %d products and %q finds %d", many, a, one, b)
		}
	}
	for _, words := range []string{"xylophone", "eeder", "bus"} {
		if n := find(t, shop.Query{Words: words}).Total; n != 0 {
			t.Errorf("%q finds %d products", words, n)
		}
	}
	if all, n := find(t, shop.Query{}).Total, find(t, shop.Query{Words: "something for my cat"}).Total; n != all {
		t.Errorf("%d products of %d are something for a cat", n, all)
	}
}

func TestSearchFilters(t *testing.T) {
	fits := func(p shop.Product) bool {
		return p.Price >= 1000 && p.Price <= 2000 && (slices.Contains(p.Categories, "Bowls") || slices.Contains(p.Categories, "Brushes"))
	}
	want := 0
	for _, p := range find(t, shop.Query{}).Products {
		if fits(p) {
			want++
		}
	}
	got := find(t, shop.Query{Min: 1000, Max: new(shop.Cents(2000)), Categories: []string{"bowls", "Brushes"}}).Products
	for _, p := range got {
		if !fits(p) {
			t.Errorf("%s does not fit: %d, %v", p.ID, p.Price, p.Categories)
		}
	}
	if len(got) != want || want < 2 {
		t.Errorf("got %d products, want %d", len(got), want)
	}
	if n := len(find(t, shop.Query{Max: new(shop.Cents(0))}).Products); n != 0 {
		t.Errorf("%d products cost nothing", n)
	}
	if only := find(t, shop.Query{Words: "timer", Min: 6400, Max: new(shop.Cents(6400))}).Products; len(only) != 1 {
		t.Errorf("a product that costs exactly as much as the limits: got %+v", only)
	}
}

func TestLookupLeavesOutUnknownIds(t *testing.T) {
	got, err := sample.NewCatalogue().Lookup(t.Context(), []string{"MU-111", "MU-000", "MU-111"})
	if err != nil || len(got) != 1 || got[0].ID != "MU-111" {
		t.Errorf("got %d products, %v", len(got), err)
	}
}

func TestProductsFromAFolder(t *testing.T) {
	file := func(text string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(text)} }
	toy := `{"id": "T-1", "title": "Toy Mouse", "price": 350, "stock": 3, "categories": ["Toys"], "images": ["t.png"]}`
	c, err := sample.OpenCatalogue(fstest.MapFS{"products.json": file("[" + toy + "]"), "images/t.png": file("picture")})
	if err != nil {
		t.Fatal(err)
	}
	if page, err := c.Search(t.Context(), shop.Query{Words: "mouse"}); err != nil || page.Total != 1 {
		t.Errorf("found %d, %v", page.Total, err)
	}
	if _, err := c.Image(t.Context(), "t.png"); err != nil {
		t.Error(err)
	}
	for name, folder := range map[string]fstest.MapFS{
		"no file":       {},
		"no picture":    {"products.json": file("[" + toy + "]")},
		"the same id":   {"products.json": file("[" + toy + "," + toy + "]"), "images/t.png": file("")},
		"unknown field": {"products.json": file(`[{"id": "T-1", "title": "Toy", "cents": 350}]`)},
		"an odd id":     {"products.json": file(`[{"id": "Toy 1", "title": "Toy", "price": 350}]`)},
		"an odd name":   {"products.json": file("[" + strings.Replace(toy, "t.png", "t 1.png", 1) + "]"), "images/t 1.png": file("")},
		"an odd kind":   {"products.json": file("[" + strings.Replace(toy, "t.png", "t.gif", 1) + "]"), "images/t.gif": file("")},
		"no id":         {"products.json": file(`[{"title": "Toy", "price": 350}]`)},
		"no title":      {"products.json": file(`[{"id": "T-1", "price": 350}]`)},
		"a gift":        {"products.json": file(`[{"id": "T-1", "title": "Toy", "price": -350}]`)},
		"a debt":        {"products.json": file(`[{"id": "T-1", "title": "Toy", "price": 350, "stock": -1}]`)},
	} {
		if _, err := sample.OpenCatalogue(folder); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPagesHoldEveryProductOnce(t *testing.T) {
	all := find(t, shop.Query{}).Products
	var got []string
	s := shop.Query{Limit: 7}
	for {
		page := find(t, s)
		if page.Total != len(all) {
			t.Errorf("a page says %d products, there are %d", page.Total, len(all))
		}
		for _, p := range page.Products {
			got = append(got, p.ID)
		}
		if page.Next == "" {
			break
		}
		s.Cursor = page.Next
	}
	want := make([]string, len(all))
	for i, p := range all {
		want[i] = p.ID
	}
	if !slices.Equal(got, want) {
		t.Errorf("the pages hold %v, want %v", got, want)
	}
	if page := find(t, shop.Query{Limit: len(all)}); page.Next != "" {
		t.Errorf("after all products there is a page %q", page.Next)
	}
	if page := find(t, shop.Query{Cursor: "1000"}); len(page.Products) != 0 || page.Next != "" {
		t.Errorf("a page after the last one: got %+v", page)
	}
	for _, cursor := range []string{"x", "-1"} {
		if _, err := sample.NewCatalogue().Search(t.Context(), shop.Query{Cursor: cursor}); shop.KindOf(err) != shop.Invalid {
			t.Errorf("cursor %q: %v", cursor, err)
		}
	}
}

func TestUnknownPictures(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../products.json", "MU-000.svg"} {
		if _, err := sample.NewCatalogue().Image(t.Context(), name); shop.KindOf(err) != shop.NotFound {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestSignIn(t *testing.T) {
	s := sample.NewCustomers()
	c, err := s.Register(t.Context(), shop.NewCustomer{Username: "Anna", Password: "right", FirstName: "Anna", LastName: "Lee"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Register(t.Context(), shop.NewCustomer{Username: "anna", Password: "x"}); shop.KindOf(err) != shop.NameTaken {
		t.Errorf("the same name in small letters: %v", err)
	}
	for _, login := range [][2]string{{"Anna", "wrong"}, {"Anna", ""}, {"Ben", "right"}, {"Ben", sample.Guest.Password}} {
		if _, err := s.SignIn(t.Context(), shop.Login{Username: login[0], Password: login[1]}); shop.KindOf(err) != shop.WrongLogin {
			t.Errorf("%v: %v", login, err)
		}
	}
	if got, err := s.SignIn(t.Context(), shop.Login{Username: "Anna", Password: "right"}); err != nil || got.ID != c.ID {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := s.SetCard(t.Context(), "c_nobody", &shop.Card{}); shop.KindOf(err) != shop.SignedOut {
		t.Errorf("a card for somebody who is not there: %v", err)
	}
}

func TestANameIsTakenOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := sample.NewCustomers()
		if _, err := s.Register(t.Context(), shop.NewCustomer{Username: "CoolCat", Password: "x"}); shop.KindOf(err) != shop.NameTaken {
			t.Errorf("the name of the guest: %v", err)
		}
		got := atOnce(5, func() error {
			_, err := s.Register(t.Context(), shop.NewCustomer{Username: "Anna", Password: "x"})
			return err
		})
		if got[""] != 1 || got[shop.NameTaken] != 4 {
			t.Errorf("five people wanted the same name: %v", got)
		}
	})
}

func TestManyPeopleSignInAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := sample.NewCustomers()
		n := runtime.GOMAXPROCS(0) + 1 // more than are let through at once
		got := atOnce(n, func() error {
			_, err := s.SignIn(t.Context(), shop.Login{Username: "Ben", Password: "x"})
			return err
		})
		if got[shop.WrongLogin] != n {
			t.Errorf("of %d people: %v", n, got)
		}
	})
}

// atOnce runs f several times at once and counts the kinds of its errors.
func atOnce(n int, f func() error) map[shop.Kind]int {
	errs := make(chan error)
	for range n {
		go func() { errs <- f() }()
	}
	kinds := map[shop.Kind]int{}
	for range n {
		kinds[shop.KindOf(<-errs)]++
	}
	return kinds
}

func TestTheSecondOfTwoWritersIsTold(t *testing.T) {
	s := sample.NewCarts()
	first, err := s.SaveCart(t.Context(), shop.Cart{ID: "p_1", Lines: []shop.Line{{Product: "MU-111", Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"", "old"} {
		if _, err := s.SaveCart(t.Context(), shop.Cart{ID: "p_1", Version: version}); shop.KindOf(err) != shop.Changed {
			t.Errorf("version %q: %v", version, err)
		}
	}
	second, err := s.SaveCart(t.Context(), first)
	if err != nil || second.Version == first.Version {
		t.Errorf("after a second change the version is %q, before it was %q, %v", second.Version, first.Version, err)
	}
	// What somebody does with their copy changes nothing in the shop.
	first.Lines[0].Quantity, second.Lines[0].Quantity = 7, 8
	if c, _ := s.Cart(t.Context(), "p_1"); c.Lines[0].Quantity != 1 {
		t.Errorf("the shop has %d now", c.Lines[0].Quantity)
	} else {
		c.Lines[0].Quantity = 9
	}
	if c, _ := s.Cart(t.Context(), "p_1"); c.Lines[0].Quantity != 1 {
		t.Errorf("the shop has %d now", c.Lines[0].Quantity)
	}
}

func TestAgentsCannotPushOutTheCartsOfPeople(t *testing.T) {
	s := sample.NewCarts()
	for i := range 6000 {
		id := "p_1"
		if i > 0 {
			id = fmt.Sprint("a_", i)
		}
		if _, err := s.SaveCart(t.Context(), shop.Cart{ID: id, Lines: []shop.Line{{Product: "MU-111", Quantity: 1}}}); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := s.Cart(t.Context(), "p_1"); err != nil || len(c.Lines) != 1 {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestEveryGuestIsSomebodyElse(t *testing.T) {
	s := sample.NewCustomers()
	a, err := s.SignIn(t.Context(), sample.Guest)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SignIn(t.Context(), sample.Guest)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID || a.Address == nil || a.Card == nil {
		t.Errorf("got %+v and %+v, want two customers who can order at once", a, b)
	}
	if _, err := s.SetAddress(t.Context(), a.ID, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ = s.Customer(t.Context(), b.ID); b.Address == nil {
		t.Error("one guest has changed the address of another one")
	}
	if _, err := s.SignIn(t.Context(), shop.Login{Username: sample.Guest.Username, Password: ""}); shop.KindOf(err) != shop.WrongLogin {
		t.Errorf("a guest without a password: %v", err)
	}
}

func TestACustomerSeesTheLastOrders(t *testing.T) {
	s := sample.NewOrders()
	var last shop.Order
	for i := range 60 {
		o, err := s.Place(t.Context(), shop.NewOrder{Cart: fmt.Sprint("p_", i), Customer: shop.Customer{ID: "c_1", Card: &shop.Card{LastFour: "1111"}}})
		if err != nil {
			t.Fatal(err)
		}
		last = o
	}
	if list, err := s.OrdersOf(t.Context(), "c_1"); err != nil || len(list) != 50 || list[0].ID != last.ID {
		t.Errorf("there are %d orders, %v", len(list), err)
	}
}

func TestAnOrderThatSomebodyLooksAtStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := sample.NewOrders()
		toy := shop.Product{ID: "T-1", Title: "Toy", Price: 350, Description: "A long text"}
		items := []shop.Item{{Product: toy, Quantity: 1}}
		if _, err := s.Place(t.Context(), shop.NewOrder{Cart: "p_1", Customer: shop.Customer{ID: "c_1", Card: &shop.Card{LastFour: "1111"}}, Items: items}); err != nil {
			t.Fatal(err)
		}
		if items[0].Product.Description != toy.Description {
			t.Error("the items of somebody else were changed")
		}
		for day := range 5 {
			time.Sleep(48 * time.Hour)
			if list, err := s.OrdersOf(t.Context(), "c_1"); err != nil || len(list) != 1 {
				t.Fatalf("look %d finds %d orders, %v", day, len(list), err)
			}
		}
	})
}

func TestACartIsOrderedOnce(t *testing.T) {
	s := sample.NewOrders()
	order := func(customer string, quantity int) (shop.Order, error) {
		return s.Place(t.Context(), shop.NewOrder{
			Cart:     "p_1",
			Customer: shop.Customer{ID: customer, Card: &shop.Card{LastFour: "1111"}},
			Items:    []shop.Item{{Product: shop.Product{ID: "MU-111"}, Quantity: quantity}},
		})
	}
	first, err := order("c_1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := order("c_1", 1); err != nil || again.ID != first.ID {
		t.Errorf("the same again: got %s after %s, %v", again.ID, first.ID, err)
	}
	if _, err := order("c_1", 2); shop.KindOf(err) != shop.CartClosed {
		t.Errorf("with another number: %v", err)
	}
	if _, err := order("c_2", 1); shop.KindOf(err) != shop.CartClosed {
		t.Errorf("by somebody else: %v", err)
	}
	if _, err := s.Place(t.Context(), shop.NewOrder{Cart: "p_2"}); shop.KindOf(err) != shop.CardRefused {
		t.Errorf("without a card: %v", err)
	}
}

func TestOrdersAreShippedAfterTenSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := sample.NewOrders()
		for _, cart := range []string{"p_1", "p_2"} {
			o, err := s.Place(t.Context(), shop.NewOrder{Cart: cart, Customer: shop.Customer{ID: "c_1", Card: &shop.Card{LastFour: "1111"}}})
			if err != nil || o.Shipped || len(o.ID) != 11 {
				t.Fatalf("got %+v, %v", o, err)
			}
			time.Sleep(6 * time.Second)
		}
		list, err := s.OrdersOf(t.Context(), "c_1")
		if err != nil || len(list) != 2 {
			t.Fatalf("got %d orders, %v", len(list), err)
		}
		if list[0].Cart != "p_2" || list[0].Shipped || !list[1].Shipped {
			t.Errorf("want the newer one first and not shipped, the older one shipped: %+v", list)
		}
	})
}
