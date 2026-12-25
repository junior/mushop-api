package sample

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"
	"time"

	"github.com/junior/mushop-api/internal/bounded"
	"github.com/junior/mushop-api/internal/shop"
)

// An order is on its way ten seconds after it was placed, so that somebody who
// shows the shop can show both states.
const packing = 10 * time.Second

// refusedCard are the last digits of the card that is always refused.
const refusedCard = "0002"

// Orders takes made-up payments and keeps the orders in memory.
type Orders struct {
	mu     sync.Mutex // held while a cart is checked and ordered
	orders *bounded.Map[shop.Order]
}

// NewOrders returns an empty list.
func NewOrders() *Orders { return &Orders{orders: bounded.New[shop.Order](most, lifetime)} }

// Place stores an order. The same cart gives the same order again. If its
// content is another one by now, the caller has to use a new cart.
func (s *Orders) Place(_ context.Context, n shop.NewOrder) (shop.Order, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if have := s.orders.Find(func(o shop.Order) bool { return o.Cart == n.Cart }); len(have) > 0 {
		o := have[0]
		same := func(a, b shop.Item) bool { return a.Product.ID == b.Product.ID && a.Quantity == b.Quantity }
		if o.Customer.ID == n.Customer.ID && slices.EqualFunc(o.Items, n.Items, same) {
			return shipped(o), nil
		}
		return shop.Order{}, &shop.Problem{Kind: shop.CartClosed, Message: "This cart was already ordered. You find it under your orders."}
	}
	if n.Customer.Card == nil || n.Customer.Card.LastFour == refusedCard {
		return shop.Order{}, &shop.Problem{Kind: shop.CardRefused, Message: "This card was refused. Try another made-up number."}
	}
	text := rand.Text()
	// An order shows the name and the price of a product. The other texts can be
	// long, and a catalogue behind the shop sends them anew for each order.
	n.Items = slices.Clone(n.Items)
	for i, it := range n.Items {
		n.Items[i].Product = shop.Product{ID: it.Product.ID, Title: it.Product.Title, Price: it.Product.Price}
	}
	o := shop.Order{ID: text[:5] + "-" + text[5:10], NewOrder: n, Placed: time.Now().UTC()}
	s.orders.Put(o.ID, o)
	return o, nil
}

// Order returns the order with this number.
func (s *Orders) Order(_ context.Context, id string) (shop.Order, error) {
	o, ok := s.orders.Get(id)
	if !ok {
		return shop.Order{}, &shop.Problem{Kind: shop.NotFound, Message: "There is no such order."}
	}
	return shipped(o), nil
}

// OrdersOf returns the last 50 orders of a customer, the newest first.
func (s *Orders) OrdersOf(_ context.Context, customer string) ([]shop.Order, error) {
	list := s.orders.Find(func(o shop.Order) bool { return o.Customer.ID == customer })
	slices.SortFunc(list, func(a, b shop.Order) int { return b.Placed.Compare(a.Placed) })
	list = list[:min(len(list), 50)] // thousands would need many megabytes at each look
	for i, o := range list {
		s.orders.Get(o.ID) // to look at it counts as a use
		list[i] = shipped(o)
	}
	return list, nil
}

func shipped(o shop.Order) shop.Order {
	o.Shipped = time.Since(o.Placed) >= packing
	return o
}
