package shop_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/shop"
)

const (
	bowl    = "MU-111" // any product with plenty in stock
	other   = "MU-141"
	few     = "MU-302" // two left
	soldOut = "MU-162"
)

// customer returns somebody new who has an address and a card.
func customer(t *testing.T, s *shop.Shop) string {
	t.Helper()
	c, err := s.Customers.SignIn(t.Context(), sample.Guest)
	must(t, err)
	return c.ID
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantKind(t *testing.T, err error, want shop.Kind) {
	t.Helper()
	if got := shop.KindOf(err); got != want {
		t.Errorf("got %q (%v), want %q", got, err, want)
	}
}

func TestSumsAddUp(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	b, err := s.PricedCart(t.Context(), cart)
	must(t, err)
	if len(b.Items) != 0 || b.Sums != (shop.Sums{}) {
		t.Errorf("an empty cart costs %+v", b.Sums)
	}
	must(t, s.AddToCart(t.Context(), cart, bowl, 2))
	must(t, s.AddToCart(t.Context(), cart, other, 1))
	b, err = s.PricedCart(t.Context(), cart)
	must(t, err)
	want := b.Items[0].Product.Price*2 + b.Items[1].Product.Price
	if b.Sums != (shop.Sums{Subtotal: want, Shipping: 499, Total: want + 499}) {
		t.Errorf("got %+v for a subtotal of %d", b.Sums, want)
	}
}

func TestAmountsAreWrittenForPeople(t *testing.T) {
	for amount, want := range map[shop.Cents]string{
		0: "$0.00", 5: "$0.05", 9_40: "$9.40", 999_99: "$999.99", 1_000_00: "$1,000.00", 10_009_40: "$10,009.40", 1_234_567_89: "$1,234,567.89",
	} {
		if got := amount.Dollars(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestShippingIsFreeForVeryLargeOrders(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	products, err := s.Search(t.Context(), shop.Query{})
	must(t, err)
	for _, p := range products.Products {
		must(t, s.AddToCart(t.Context(), cart, p.ID, 99))
	}
	b, err := s.PricedCart(t.Context(), cart)
	must(t, err)
	if b.Sums.Subtotal < 1_000_000 || b.Sums.Shipping != 0 || b.Sums.Total != b.Sums.Subtotal {
		t.Errorf("got %+v", b.Sums)
	}
}

func TestQuantitiesAreAddedAndLimited(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	for _, n := range []int{0, -5, 100} {
		wantKind(t, s.AddToCart(t.Context(), cart, bowl, n), shop.Invalid)
	}
	wantKind(t, s.SetQuantity(t.Context(), cart, bowl, -1), shop.Invalid)
	wantKind(t, s.SetQuantity(t.Context(), cart, bowl, 100), shop.Invalid)
	wantKind(t, s.AddToCart(t.Context(), cart, "MU-000", 1), shop.NotFound)
	must(t, s.AddToCart(t.Context(), cart, bowl, 60))
	must(t, s.AddToCart(t.Context(), cart, bowl, 60))
	if got := quantity(t, s, cart, bowl); got != 99 {
		t.Errorf("60 and 60 give %d, want 99", got)
	}
	must(t, s.SetQuantity(t.Context(), cart, bowl, 3))
	must(t, s.SetQuantity(t.Context(), cart, other, 4))
	if a, b := quantity(t, s, cart, bowl), quantity(t, s, cart, other); a != 3 || b != 4 {
		t.Errorf("got %d and %d, want 3 and 4", a, b)
	}
	must(t, s.SetQuantity(t.Context(), cart, bowl, 0))
	must(t, s.SetQuantity(t.Context(), cart, bowl, 0))
	if got := quantity(t, s, cart, bowl); got != 0 {
		t.Errorf("%d are left after setting it to 0", got)
	}
}

func TestACartHasRoomForFiftyProducts(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	s.Catalogue = catalogue(func(ids []string) (all []shop.Product, _ error) {
		for _, id := range ids {
			all = append(all, shop.Product{ID: id, Price: 1, Stock: 1})
		}
		return all, nil
	})
	for i := range 50 {
		must(t, s.AddToCart(t.Context(), cart, fmt.Sprint("p", i), 1))
	}
	wantKind(t, s.AddToCart(t.Context(), cart, "p50", 1), shop.Invalid)
	must(t, s.AddToCart(t.Context(), cart, "p49", 1))
}

func TestWhatTheCatalogueSaysIsChecked(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	must(t, s.AddToCart(t.Context(), cart, bowl, 1))
	s.Catalogue = catalogue(func([]string) ([]shop.Product, error) { return []shop.Product{{ID: other, Price: 1}}, nil })
	if found, err := s.Lookup(t.Context(), []string{bowl}); err != nil || len(found) != 0 {
		t.Errorf("a product that nobody asked for: got %+v, %v", found, err)
	}
	// A product that is no longer sold costs nothing, and neither does its way.
	if b, err := s.PricedCart(t.Context(), cart); err != nil || len(b.Items) != 0 || b.Sums != (shop.Sums{}) {
		t.Errorf("got %+v, %v", b, err)
	}
}

func TestSomebodyElseSavesTheCartFirst(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	changed := &shop.Problem{Kind: shop.Changed, Message: "It has changed."}
	works := s.Carts
	s.Carts = failing(works, 0, 3, changed)
	must(t, s.AddToCart(t.Context(), person, bowl, 1))
	if got := quantity(t, s, person, bowl); got != 1 {
		t.Errorf("after three tries there are %d", got)
	}
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	s.Carts = failing(works, 0, 100, changed)
	wantKind(t, s.AddToCart(t.Context(), person, bowl, 1), shop.Unavailable)
	err = s.TakeOver(t.Context(), picked.ID, picked.Version, person)
	if wantKind(t, err, shop.Changed); !strings.Contains(err.Error(), "The list has changed") {
		t.Errorf("the person reads %q", err)
	}
	_, err = s.CancelAgentCart(t.Context(), picked.ID)
	wantKind(t, err, shop.Unavailable)
}

func TestTakenAgainAfterALineWasRemoved(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	must(t, s.AddToCart(t.Context(), person, bowl, 1))
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 2}, {Product: other, Quantity: 1}})
	must(t, err)
	for range 2 {
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		if a, b := quantity(t, s, person, bowl), quantity(t, s, person, other); a != 3 || b != 1 {
			t.Fatalf("the person has %d and %d", a, b)
		}
		must(t, s.SetQuantity(t.Context(), person, other, 0))
	}
	if b, err := s.PricedCart(t.Context(), person); err != nil || !slices.Equal(b.From, []string{picked.ID}) {
		t.Errorf("it came from %v, %v", b.From, err)
	}
}

// What a person had before is never taken away.
func TestAListAddsNoMoreThanThereIs(t *testing.T) {
	for _, c := range []struct{ stock, before, want int }{{2, 1, 2}, {2, 3, 3}, {0, 1, 1}, {1000, 98, 99}} {
		s, person := sample.New(), shop.NewCartID()
		must(t, s.AddToCart(t.Context(), person, bowl, c.before))
		picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 5}, {Product: other, Quantity: 1}})
		must(t, err)
		s.Catalogue = catalogue(func([]string) ([]shop.Product, error) {
			return []shop.Product{{ID: bowl, Price: 1, Stock: c.stock}, {ID: other, Price: 1, Stock: 1}}, nil
		})
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		if got := quantity(t, s, person, bowl); got != c.want {
			t.Errorf("of %d the person had %d and has %d", c.stock, c.before, got)
		}
	}
}

func TestAPersonGetsWhatThereIs(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	who := customer(t, s)
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: soldOut, Quantity: 1}, {Product: few, Quantity: 5}, {Product: bowl, Quantity: 1}})
	must(t, err)
	if len(picked.Items) != 3 {
		t.Fatalf("the agent sees %d lines, want all, so that it learns why", len(picked.Items))
	}
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	if a, b, c := quantity(t, s, person, soldOut), quantity(t, s, person, few), quantity(t, s, person, bowl); a != 0 || b != 2 || c != 1 {
		t.Fatalf("the person has %d, %d and %d", a, b, c)
	}
	o, err := s.PlaceOrder(t.Context(), who, person)
	must(t, err)
	if after, _ := s.AgentCart(t.Context(), picked.ID); after.State != shop.Ordered || after.Order != o.ID {
		t.Errorf("the agent sees %q, although everything that could be bought was ordered", after.State)
	}

	only, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: soldOut, Quantity: 1}})
	must(t, err)
	wantKind(t, s.TakeOver(t.Context(), only.ID, only.Version, shop.NewCartID()), shop.CartEmpty)
}

func TestTheListOfAnAgentLastsADay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, person := sample.New(), shop.NewCartID()
		picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
		must(t, err)
		if left := time.Until(picked.Until); left != 24*time.Hour {
			t.Errorf("it ends in %v", left)
		}
		time.Sleep(23 * time.Hour)
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		time.Sleep(23 * time.Hour)
		if b, err := s.AgentCart(t.Context(), picked.ID); err != nil || b.State != shop.Taken {
			t.Errorf("a day after it was taken: %q, %v", b.State, err)
		}
		_, err = s.PlaceOrder(t.Context(), customer(t, s), person)
		must(t, err)
		time.Sleep(23 * time.Hour)
		after, err := s.CancelAgentCart(t.Context(), picked.ID)
		if err != nil || after.State != shop.Ordered {
			t.Errorf("a day after it was ordered: %q, %v", after.State, err)
		}
		time.Sleep(2 * time.Hour)
		_, err = s.AgentCart(t.Context(), picked.ID)
		wantKind(t, err, shop.NotFound)
		_, err = s.FillAgentCart(t.Context(), picked.ID, []shop.Line{{Product: bowl, Quantity: 1}})
		wantKind(t, err, shop.NotFound)
	})
}

// The cart of a person that is used every day lives longer than the list.
func TestAListThatIsGoneStaysGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, person := sample.New(), shop.NewCartID()
		picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
		must(t, err)
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		must(t, s.SetQuantity(t.Context(), person, bowl, 0))
		for range 4 {
			time.Sleep(24 * time.Hour)
			must(t, s.AddToCart(t.Context(), person, other, 1))
		}
		_, err = s.PlaceOrder(t.Context(), customer(t, s), person)
		must(t, err)
		_, err = s.AgentCart(t.Context(), picked.ID)
		wantKind(t, err, shop.NotFound)
	})
}

func TestNumbersCanBeChangedWhileTheCatalogueIsDown(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	must(t, s.AddToCart(t.Context(), cart, bowl, 1))
	works := s.Catalogue
	s.Catalogue = catalogue(func([]string) ([]shop.Product, error) {
		return nil, &shop.Problem{Kind: shop.Unavailable, Message: "The catalog does not answer."}
	})
	must(t, s.SetQuantity(t.Context(), cart, bowl, 4))
	wantKind(t, s.SetQuantity(t.Context(), cart, other, 1), shop.Unavailable)
	s.Catalogue = works
	if got := quantity(t, s, cart, bowl); got != 4 {
		t.Errorf("got %d", got)
	}
}

func TestAnAddressNeedsEverything(t *testing.T) {
	s := sample.New()
	who := customer(t, s)
	for name, part := range map[string]func(*shop.Address) *string{
		"house number": func(a *shop.Address) *string { return &a.Number },
		"street":       func(a *shop.Address) *string { return &a.Street },
		"city":         func(a *shop.Address) *string { return &a.City },
		"postal code":  func(a *shop.Address) *string { return &a.Postcode },
		"country":      func(a *shop.Address) *string { return &a.Country },
	} {
		for value, want := range map[string]string{" ": "Enter the " + name + ".", strings.Repeat("a", 200): "The " + name + " is too long."} {
			a := shop.Address{Number: "1", Street: "a", City: "b", Postcode: "c", Country: "d"}
			*part(&a) = value
			if _, err := s.SetAddress(t.Context(), who, a); shop.KindOf(err) != shop.Invalid || err.Error() != want {
				t.Errorf("%v, want %s", err, want)
			}
		}
	}
}

func TestOrderNeedsEverything(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	order := func(who string) error { _, err := s.PlaceOrder(t.Context(), who, cart); return err }
	wantKind(t, order("c_nobody"), shop.SignedOut)

	c, err := s.Register(t.Context(), shop.NewCustomer{Username: "a", Password: "b", FirstName: "c", LastName: "d"})
	must(t, err)
	wantKind(t, order(c.ID), shop.CartEmpty)
	_, err = (&shop.Shop{Customers: s.Customers}).PlaceOrder(t.Context(), c.ID, "") // no cart yet, so nobody is asked for it
	wantKind(t, err, shop.CartEmpty)
	must(t, s.AddToCart(t.Context(), cart, bowl, 1))
	if err := order(c.ID); shop.KindOf(err) != shop.Invalid || !strings.Contains(err.Error(), "address") {
		t.Errorf("without an address: %v", err)
	}
	_, err = s.SetAddress(t.Context(), c.ID, shop.Address{Number: "1", Street: "a", City: "b", Postcode: "c", Country: "d"})
	must(t, err)
	if err := order(c.ID); shop.KindOf(err) != shop.Invalid || !strings.Contains(err.Error(), "card") {
		t.Errorf("without a card: %v", err)
	}
	_, err = s.SetCard(t.Context(), c.ID, "4000 0000 0000 0002", "1/30")
	must(t, err)
	wantKind(t, order(c.ID), shop.CardRefused)
	_, err = s.SetCard(t.Context(), c.ID, "4111111111111111", "1/30")
	must(t, err)
	must(t, s.AddToCart(t.Context(), cart, soldOut, 1))
	wantKind(t, order(c.ID), shop.SoldOut)
	must(t, s.SetQuantity(t.Context(), cart, soldOut, 0))
	must(t, s.AddToCart(t.Context(), cart, few, 3))
	wantKind(t, order(c.ID), shop.SoldOut)
	must(t, s.SetQuantity(t.Context(), cart, few, 2))
	must(t, order(c.ID))
}

func TestCartIsOrderedOnce(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	who := customer(t, s)
	must(t, s.AddToCart(t.Context(), cart, bowl, 2))
	var mu sync.Mutex
	numbers := map[string]bool{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			o, err := s.PlaceOrder(t.Context(), who, cart)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			numbers[o.ID] = true
			mu.Unlock()
		})
	}
	wg.Wait()
	list, err := s.OrdersOf(t.Context(), who)
	must(t, err)
	if len(numbers) != 1 || len(list) != 1 {
		t.Errorf("20 clicks gave %d numbers and %d orders", len(numbers), len(list))
	}
	wantKind(t, s.AddToCart(t.Context(), cart, bowl, 1), shop.CartClosed)
}

func TestOrdersBelongToOneCustomer(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	anna, ben := customer(t, s), customer(t, s)
	must(t, s.AddToCart(t.Context(), cart, bowl, 1))
	o, err := s.PlaceOrder(t.Context(), anna, cart)
	must(t, err)
	_, err = s.Order(t.Context(), ben, o.ID)
	wantKind(t, err, shop.NotFound)
	_, err = s.PlaceOrder(t.Context(), ben, cart)
	wantKind(t, err, shop.NotFound)
	list, err := s.OrdersOf(t.Context(), ben)
	must(t, err)
	if len(list) != 0 {
		t.Errorf("ben sees %d orders of anna", len(list))
	}
}

// terse is an order service that does not say what was ordered.
type terse struct{ shop.Orders }

func (s terse) Place(ctx context.Context, n shop.NewOrder) (shop.Order, error) {
	o, err := s.Orders.Place(ctx, n)
	o.Items = nil
	return o, err
}

func TestAgentPicksAndPersonOrders(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	who := customer(t, s)
	must(t, s.AddToCart(t.Context(), person, bowl, 1))

	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}, {Product: other, Quantity: 1}, {Product: bowl, Quantity: 1}})
	must(t, err)
	if len(picked.Items) != 2 || picked.Items[0].Quantity != 2 {
		t.Fatalf("lines for the same product were not put together: %+v", picked.Lines)
	}
	wantKind(t, s.TakeOver(t.Context(), picked.ID, "0", person), shop.Changed)
	for range 2 { // the second click changes nothing
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	}
	if a, b := quantity(t, s, person, bowl), quantity(t, s, person, other); a != 3 || b != 1 {
		t.Errorf("the person has %d and %d, want 3 and 1", a, b)
	}
	_, err = s.FillAgentCart(t.Context(), picked.ID, []shop.Line{{Product: other, Quantity: 9}})
	wantKind(t, err, shop.CartClosed)

	s.Orders = terse{s.Orders}
	o, err := s.PlaceOrder(t.Context(), who, person)
	must(t, err)
	after, err := s.AgentCart(t.Context(), picked.ID)
	must(t, err)
	if after.State != shop.Ordered || after.Order != o.ID {
		t.Errorf("the agent sees %q and %q, want ordered and %q", after.State, after.Order, o.ID)
	}
	wantKind(t, s.TakeOver(t.Context(), picked.ID, after.Version, shop.NewCartID()), shop.CartClosed)
}

func TestAgentLearnsNothingAboutAnotherPurchase(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	who := customer(t, s)
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 2}})
	must(t, err)
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	must(t, s.SetQuantity(t.Context(), person, bowl, 1))
	must(t, s.AddToCart(t.Context(), person, other, 1))
	_, err = s.PlaceOrder(t.Context(), who, person)
	must(t, err)
	after, err := s.AgentCart(t.Context(), picked.ID)
	must(t, err)
	if after.State != shop.Canceled || after.Order != "" {
		t.Errorf("the agent sees %q and %q, want canceled and nothing", after.State, after.Order)
	}
}

func TestEmptiedCartForgetsTheAgent(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	who := customer(t, s)
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	must(t, s.EmptyCart(t.Context(), person))
	must(t, s.AddToCart(t.Context(), person, bowl, 1))
	_, err = s.PlaceOrder(t.Context(), who, person)
	must(t, err)
	if after, err := s.AgentCart(t.Context(), picked.ID); err != nil || after.State != shop.Taken {
		t.Errorf("the agent sees %q, %v", after.State, err)
	}
}

func TestAListCanBeOrderedInAnyBrowser(t *testing.T) {
	s, chat, laptop := sample.New(), shop.NewCartID(), shop.NewCartID()
	who := customer(t, s)
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, chat))
	wantKind(t, s.TakeOver(t.Context(), picked.ID, picked.Version, laptop), shop.Changed) // an old page
	seen, err := s.AgentCart(t.Context(), picked.ID)
	must(t, err)
	must(t, s.TakeOver(t.Context(), picked.ID, seen.Version, laptop))
	if a, b := quantity(t, s, chat, bowl), quantity(t, s, laptop, bowl); a != 1 || b != 1 {
		t.Fatalf("the two browsers have %d and %d", a, b)
	}

	o, err := s.PlaceOrder(t.Context(), who, chat)
	must(t, err)
	if after, _ := s.AgentCart(t.Context(), picked.ID); after.State != shop.Ordered || after.Order != o.ID {
		t.Errorf("the first browser ordered, and the agent sees %q", after.State)
	}
}

func TestAListStaysWithTheBrowserThatTookItLast(t *testing.T) {
	s, chat, laptop := sample.New(), shop.NewCartID(), shop.NewCartID()
	who := customer(t, s)
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	for _, browser := range []string{chat, laptop} {
		seen, err := s.AgentCart(t.Context(), picked.ID)
		must(t, err)
		must(t, s.TakeOver(t.Context(), picked.ID, seen.Version, browser))
	}
	must(t, s.AddToCart(t.Context(), chat, other, 1))
	must(t, s.SetQuantity(t.Context(), chat, bowl, 0))
	_, err = s.PlaceOrder(t.Context(), who, chat)
	must(t, err)
	if after, _ := s.AgentCart(t.Context(), picked.ID); after.State != shop.Taken {
		t.Errorf("the first browser ordered something else, and the agent sees %q", after.State)
	}
}

// Otherwise ordering would take longer with each list.
func TestACartRemembersOnlyTheLastLists(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	who := customer(t, s)
	var lists []string
	for range shop.MaxLines + 1 {
		picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
		must(t, err)
		must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		lists = append(lists, picked.ID)
	}
	_, err := s.PlaceOrder(t.Context(), who, person)
	must(t, err)
	for i, want := range map[int]shop.State{0: shop.Taken, 1: shop.Ordered, shop.MaxLines: shop.Ordered} {
		if got, _ := s.AgentCart(t.Context(), lists[i]); got.State != want {
			t.Errorf("list %d is %q, not %q", i, got.State, want)
		}
	}
}

func TestTakenAgainAfterTheCartWasEmptied(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	must(t, s.EmptyCart(t.Context(), person))
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	if got := quantity(t, s, person, bowl); got != 1 {
		t.Errorf("the person has %d", got)
	}
}

func TestTakingOverCanBeRepeatedAfterAFailure(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}})
	must(t, err)
	works := s.Carts
	s.Carts = failing(works, 1, 100, errors.New("the service is down")) // between the two carts
	if err := s.TakeOver(t.Context(), picked.ID, picked.Version, person); err == nil {
		t.Fatal("the second write did not fail")
	}
	s.Carts = works
	must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
	if got := quantity(t, s, person, bowl); got != 1 {
		t.Errorf("the person has %d", got)
	}
}

func TestAgentReachesNoCartOfAPerson(t *testing.T) {
	s, person := sample.New(), shop.NewCartID()
	must(t, s.AddToCart(t.Context(), person, bowl, 1))
	_, err := s.AgentCart(t.Context(), person)
	wantKind(t, err, shop.NotFound)
	_, err = s.FillAgentCart(t.Context(), person, []shop.Line{{Product: bowl, Quantity: 5}})
	wantKind(t, err, shop.NotFound)
	_, err = s.CancelAgentCart(t.Context(), person)
	wantKind(t, err, shop.NotFound)
	if got := quantity(t, s, person, bowl); got != 1 {
		t.Errorf("the person's cart has %d", got)
	}
}

func TestAgentCartIsChecked(t *testing.T) {
	s := sample.New()
	_, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 0}})
	wantKind(t, err, shop.Invalid)
	_, err = s.FillAgentCart(t.Context(), "", []shop.Line{{Product: "MU-000", Quantity: 1}, {Product: "../x", Quantity: 1}})
	wantKind(t, err, shop.NotFound)
	_, err = s.FillAgentCart(t.Context(), "a_nothing", []shop.Line{{Product: bowl, Quantity: 1}})
	wantKind(t, err, shop.NotFound)
	for _, n := range []int{10, 100, math.MaxInt} {
		_, err = s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 90}, {Product: bowl, Quantity: n}})
		wantKind(t, err, shop.Invalid)
	}
	got, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: "MU-000", Quantity: 1}, {Product: soldOut, Quantity: 3}, {Product: few, Quantity: 5}, {Product: bowl, Quantity: 1}, {Product: bowl, Quantity: 2}})
	must(t, err)
	if want := []shop.Line{{Product: soldOut, Quantity: 3}, {Product: few, Quantity: 5}, {Product: bowl, Quantity: 3}}; !slices.Equal(got.Lines, want) {
		t.Errorf("got %+v, want %+v", got.Lines, want)
	}
	c, err := s.FillAgentCart(t.Context(), "", nil)
	must(t, err)
	b, err := s.CancelAgentCart(t.Context(), c.ID)
	must(t, err)
	if b.State != shop.Canceled {
		t.Errorf("a canceled cart is %q", b.State)
	}
	wantKind(t, s.TakeOver(t.Context(), c.ID, b.Version, shop.NewCartID()), shop.CartClosed)
}

func TestIdsFromOutsideGoNoFurther(t *testing.T) {
	s := &shop.Shop{} // without any part, so a call of one would be a crash
	for _, id := range []string{"", ".", "..", "../../admin?a=1", "a/b", "a%2Fb", "a b", "-a", "a\nb", strings.Repeat("a", 65)} {
		_, err := s.Product(t.Context(), id)
		wantKind(t, err, shop.NotFound)
		_, err = s.Image(t.Context(), id)
		wantKind(t, err, shop.NotFound)
		_, err = s.Order(t.Context(), "c_1", id)
		wantKind(t, err, shop.NotFound)
		_, err = s.AgentCart(t.Context(), "a_"+id+"/")
		wantKind(t, err, shop.NotFound)
	}
	_, err := s.AgentCart(t.Context(), shop.NewCartID())
	wantKind(t, err, shop.NotFound)
}

func TestWords(t *testing.T) {
	hindi := "\u092c\u093f\u0932\u094d\u0932\u0940" // cat, with three vowel signs
	for text, want := range map[string]string{
		"A \u201cLong-Coat\u201d Slicker\u2026":        "a|long-coat|slicker",
		hindi + ", " + hindi:                           hindi + "|" + hindi,
		"My cat's and my dog\u2019s":                   "my|cats|and|my|dogs",
		"Cat\u00b4s and dog`s":                         "cats|and|dogs",
		"I take the first one \u2764\ufe0f \U0001f408": "i|take|the|first|one",
		"I take 1\ufe0f\u20e3 \u2764\ufe0e":            "i|take|1",
		" \u00a0?! ":                                   "",
	} {
		if got := strings.Join(shop.Words(text), "|"); got != want {
			t.Errorf("the words of %q are %q", text, got)
		}
	}
}

func TestAnEndlessSearchIsRefused(t *testing.T) {
	s, long := sample.New(), strings.Repeat("a", 2001)
	for _, q := range []shop.Query{{Words: long + long}, {Categories: []string{long, long}}, {Categories: make([]string, 500)}, {Cursor: long + long}, {Words: long, Cursor: long}} {
		_, err := s.Search(t.Context(), q)
		if wantKind(t, err, shop.Invalid); !strings.Contains(err.Error(), "too long") {
			t.Error(err)
		}
	}
	if _, err := s.Search(t.Context(), shop.Query{Words: long, Categories: []string{"Bowls", "Beds"}}); err != nil {
		t.Error(err)
	}
}

// careless is an order service that ignores whose orders it is asked for.
type careless struct{ shop.Orders }

func (careless) OrdersOf(context.Context, string) ([]shop.Order, error) {
	return []shop.Order{{ID: "1", Customer: shop.Customer{ID: "c_somebody"}}}, nil
}

func TestOrdersOfOthersAreNeverShown(t *testing.T) {
	s := sample.New()
	s.Orders = careless{s.Orders}
	_, err := s.OrdersOf(t.Context(), "c_me")
	wantKind(t, err, shop.Unavailable)
}

func TestFormsAreChecked(t *testing.T) {
	s := sample.New()
	good := shop.NewCustomer{Username: "anna", Password: "x", FirstName: "Anna", LastName: "Lee"}
	for name, change := range map[string]func(*shop.NewCustomer){
		"no name":          func(n *shop.NewCustomer) { n.Username = "  " },
		"colon in name":    func(n *shop.NewCustomer) { n.Username = "a:b" },
		"no password":      func(n *shop.NewCustomer) { n.Password = "" },
		"long password":    func(n *shop.NewCustomer) { n.Password = strings.Repeat("a", 257) },
		"not text":         func(n *shop.NewCustomer) { n.LastName = "a\xff" },
		"no first name":    func(n *shop.NewCustomer) { n.FirstName = "" },
		"line end in name": func(n *shop.NewCustomer) { n.LastName = "a\nb" },
		"name too long":    func(n *shop.NewCustomer) { n.Username = strings.Repeat("a", 65) },
	} {
		n := good
		change(&n)
		if _, err := s.Register(t.Context(), n); shop.KindOf(err) != shop.Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	good.Password = strings.Repeat("\u00fc", 256) // characters count, not bytes
	c, err := s.Register(t.Context(), good)
	must(t, err)
	for number, want := range map[string]string{"4111-1111-1111-1234": "1234", "42": "0042", "visa": "0000"} {
		c, err = s.SetCard(t.Context(), c.ID, number, "1/30")
		must(t, err)
		if c.Card.LastFour != want {
			t.Errorf("%q is stored as %q, want %q", number, c.Card.LastFour, want)
		}
	}
	_, err = s.SetCard(t.Context(), c.ID, "", "4111111111111111") // the number in the wrong field is not kept
	wantKind(t, err, shop.Invalid)
	_, err = s.SetCard(t.Context(), c.ID, "1111", "12/2030")
	must(t, err)
	wantKind(t, s.Subscribe("nobody"), shop.Invalid)
	must(t, s.Subscribe(" a@example.com "))
}

func TestOrderStandsWhenTheCartCannotBeClosed(t *testing.T) {
	s, cart := sample.New(), shop.NewCartID()
	who := customer(t, s)
	s.Carts = failing(s.Carts, 1, 100, errors.New("the service is down"))
	must(t, s.AddToCart(t.Context(), cart, bowl, 1))
	first, err := s.PlaceOrder(t.Context(), who, cart)
	must(t, err)
	again, err := s.PlaceOrder(t.Context(), who, cart)
	must(t, err)
	if first.ID != again.ID {
		t.Errorf("the same cart gave %s and %s", first.ID, again.ID)
	}
}

// silent is a cart service that needs a second to close a cart, and an hour for
// everything else. The visitor leaves while the order is placed.
type silent struct {
	shop.Orders
	shop.Carts
	leave context.CancelFunc
}

func (s *silent) Place(ctx context.Context, n shop.NewOrder) (shop.Order, error) {
	s.leave()
	if ctx.Err() != nil {
		return shop.Order{}, ctx.Err()
	}
	return s.Orders.Place(ctx, n)
}

func (s *silent) SaveCart(ctx context.Context, c shop.Cart) (shop.Cart, error) {
	wait := time.Hour
	if c.State == shop.Ordered {
		wait = time.Second
	}
	select {
	case <-ctx.Done():
		return shop.Cart{}, ctx.Err()
	case <-time.After(wait):
		return s.Carts.SaveCart(ctx, c)
	}
}

func TestAnOrderDoesNotWaitLongForTheCarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, person := sample.New(), shop.NewCartID()
		who := customer(t, s)
		for range 5 {
			picked, err := s.FillAgentCart(t.Context(), "", []shop.Line{{Product: bowl, Quantity: 1}, {Product: other, Quantity: 1}})
			must(t, err)
			must(t, s.TakeOver(t.Context(), picked.ID, picked.Version, person))
		}
		must(t, s.SetQuantity(t.Context(), person, other, 0)) // so the agents' lists are canceled, not ordered
		ctx, leave := context.WithCancel(t.Context())
		slow := &silent{s.Orders, s.Carts, leave}
		s.Orders, s.Carts = slow, slow
		start := time.Now()
		_, err := s.PlaceOrder(ctx, who, person)
		must(t, err)
		if took := time.Since(start); took != 3*time.Second {
			t.Errorf("it took %v", took)
		}
		if c, err := s.Carts.Cart(t.Context(), person); err != nil || c.State != shop.Ordered {
			t.Errorf("the cart of somebody who left is %q, %v", c.State, err)
		}
	})
}

func quantity(t *testing.T, s *shop.Shop, cart, product string) int {
	t.Helper()
	b, err := s.PricedCart(t.Context(), cart)
	must(t, err)
	for _, i := range b.Items {
		if i.Product.ID == product {
			return i.Quantity
		}
	}
	return 0
}

// catalogue stands in for a service that knows products.
type catalogue func(ids []string) ([]shop.Product, error)

func (c catalogue) Lookup(_ context.Context, ids []string) ([]shop.Product, error) { return c(ids) }

func (catalogue) Search(context.Context, shop.Query) (shop.Page, error) { return shop.Page{}, nil }

func (catalogue) Image(context.Context, string) (shop.Image, error) { return shop.Image{}, nil }

// failing returns carts that can be saved a few times, then not for some times,
// and then again.
func failing(c shop.Carts, good, bad int, err error) shop.Carts {
	return &carts{Carts: c, good: good, bad: bad, err: err}
}

type carts struct {
	shop.Carts
	good, bad int
	err       error
}

func (c *carts) SaveCart(ctx context.Context, changed shop.Cart) (shop.Cart, error) {
	if c.good--; c.good < 0 && c.good >= -c.bad {
		return shop.Cart{}, c.err
	}
	return c.Carts.SaveCart(ctx, changed)
}
