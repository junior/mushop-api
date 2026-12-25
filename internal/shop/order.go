package shop

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
)

// PlaceOrder orders what is in a cart, for a customer who is signed in.
//
// A cart is ordered once. If the same cart is ordered again, because of a
// double click or because the first answer got lost, the first order comes back.
func (s *Shop) PlaceOrder(ctx context.Context, customer, cart string) (Order, error) {
	if cart == "" {
		return Order{}, problem(CartEmpty, "Your cart is empty.")
	}
	who, err := s.Customers.Customer(ctx, customer)
	if err != nil {
		return Order{}, err
	}
	c, err := s.Carts.Cart(ctx, cart)
	if err != nil {
		return Order{}, err
	}
	if c.State == Ordered {
		return s.Order(ctx, customer, c.Order)
	}
	b, err := s.price(ctx, c)
	if err != nil {
		return Order{}, err
	}
	for _, i := range b.Items {
		if i.Product.Stock < i.Quantity {
			return Order{}, soldOut(i)
		}
	}
	switch {
	case len(b.Items) == 0:
		return Order{}, problem(CartEmpty, "Your cart is empty.")
	case who.Address == nil:
		return Order{}, problem(Invalid, "Enter the address for the delivery first.")
	case who.Card == nil:
		return Order{}, problem(Invalid, "Enter a card for the payment first.")
	}
	ctx = context.WithoutCancel(ctx) // somebody who leaves now has ordered
	o, err := s.Orders.Place(ctx, NewOrder{Cart: c.ID, Customer: who, Items: b.Items, Sums: b.Sums})
	if err != nil {
		return Order{}, err
	}
	// The order exists from here on. So nothing below may turn it into an error or
	// take long.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	mark := func(id string, end func(*Cart)) {
		if err := s.close(ctx, id, end); err != nil {
			slog.WarnContext(ctx, "a cart could not be marked as ordered", "error", cmp.Or(errors.Unwrap(err), err))
		}
	}
	mark(c.ID, func(c *Cart) { c.State, c.Order = Ordered, o.ID })
	for _, id := range c.From {
		mark(id, func(picked *Cart) {
			switch {
			case holds(b.Items, picked.Lines):
				picked.State, picked.Order, picked.Until = Ordered, o.ID, oneMoreDay()
			case picked.By == c.ID: // otherwise another browser has taken it since then
				// The person bought something else. That is not the agent's business.
				picked.State = Canceled
			}
		})
	}
	return o, nil
}

// holds reports whether all of these lines are among the items.
func holds(items []Item, lines []Line) bool {
	for _, l := range lines {
		if !slices.ContainsFunc(items, func(i Item) bool { return i.Product.ID == l.Product && i.Quantity >= l.Quantity }) {
			return false
		}
	}
	return true
}

// OrdersOf returns the orders of a customer, the newest first.
func (s *Shop) OrdersOf(ctx context.Context, customer string) ([]Order, error) {
	list, err := s.Orders.OrdersOf(ctx, customer)
	if err != nil {
		return nil, err
	}
	for _, o := range list {
		if o.Customer.ID != customer {
			// A service that ignores the question would show everybody's orders.
			return nil, &Problem{Kind: Unavailable, Message: "Your orders cannot be shown at the moment.", Cause: errors.New("the order service sent orders of other customers")}
		}
	}
	return list, nil
}

// Order returns an order of a customer. Somebody else's order is not found.
func (s *Shop) Order(ctx context.Context, customer, id string) (Order, error) {
	if !ValidID(id) {
		return Order{}, problem(NotFound, "There is no such order.")
	}
	o, err := s.Orders.Order(ctx, id)
	if err == nil && o.Customer.ID != customer {
		err = problem(NotFound, "There is no such order.")
	}
	if err != nil {
		return Order{}, err
	}
	return o, nil
}

func soldOut(i Item) *Problem {
	message := fmt.Sprintf("%s is sold out. Take it out of your cart to order the rest.", i.Product.Title)
	if i.Product.Stock > 0 {
		message = fmt.Sprintf("Only %d of %s left. Lower the number in your cart.", i.Product.Stock, i.Product.Title)
	}
	return &Problem{Kind: SoldOut, Message: message, Product: i.Product.ID}
}

// close ends a cart. One that was canceled or ordered stays as it is, and one
// that is gone stays gone.
func (s *Shop) close(ctx context.Context, id string, end func(*Cart)) error {
	for range 5 {
		c, err := s.Carts.Cart(ctx, id)
		if err != nil {
			return err
		}
		if c.Version == "" || c.State != Open && c.State != Taken {
			return nil
		}
		end(&c)
		if _, err = s.Carts.SaveCart(ctx, c); KindOf(err) != Changed {
			return err
		}
	}
	return problem(Unavailable, "The cart is being changed from several places at once. Try again.")
}
