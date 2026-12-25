package shop

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"time"
)

// An agent fills a cart of its own, and a person puts it into theirs and orders.
// Nothing in this file places an order.

// oneMoreDay is how long the cart of an agent lasts after something happened to
// it. Somebody who says "I will look at it tomorrow" should still find it.
func oneMoreDay() time.Time { return time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour) }

// AgentCart returns the cart of an agent.
func (s *Shop) AgentCart(ctx context.Context, id string) (PricedCart, error) {
	if !strings.HasPrefix(id, agentCart) || !ValidID(id) {
		return PricedCart{}, noCart()
	}
	b, err := s.PricedCart(ctx, id)
	if err == nil && time.Now().After(b.Until) { // also true if there is none
		err = noCart()
	}
	if err != nil {
		return PricedCart{}, err
	}
	return b, nil
}

// FillAgentCart replaces the content of an agent's cart. An empty id makes a
// new cart.
//
// Products that do not exist are left out. If there are fewer of one than
// wanted, or none, its line stays as it is, so that the agent sees why the cart
// cannot be ordered like this.
func (s *Shop) FillAgentCart(ctx context.Context, id string, lines []Line) (PricedCart, error) {
	lines, err := tidy(lines)
	if err != nil {
		return PricedCart{}, err
	}
	b, err := s.price(ctx, Cart{Lines: lines})
	if err != nil {
		return PricedCart{}, err
	}
	if len(lines) > 0 && len(b.Items) == 0 {
		return PricedCart{}, &Problem{Kind: NotFound, Message: "There are no such products. Search the catalog for their ids.", Product: lines[0].Product}
	}
	lines = nil
	for _, i := range b.Items {
		lines = append(lines, Line{Product: i.Product.ID, Quantity: i.Quantity})
	}
	if id == "" {
		id = agentCart + rand.Text()
	} else if _, err := s.AgentCart(ctx, id); err != nil {
		return PricedCart{}, err
	}
	if err := s.change(ctx, id, func(c *Cart) error { c.Lines, c.Until = lines, oneMoreDay(); return nil }); err != nil {
		return PricedCart{}, err
	}
	return s.AgentCart(ctx, id)
}

// CancelAgentCart ends the cart of an agent. What a person has already put into
// their own cart stays there.
func (s *Shop) CancelAgentCart(ctx context.Context, id string) (PricedCart, error) {
	if _, err := s.AgentCart(ctx, id); err != nil {
		return PricedCart{}, err
	}
	if err := s.close(ctx, id, func(c *Cart) { c.State = Canceled }); err != nil {
		return PricedCart{}, err
	}
	return s.AgentCart(ctx, id)
}

// TakeOver puts what an agent has picked into the cart of a person, but not
// more of it than there is. From and into are the ids of the two carts, and the
// version is the one that the person has seen.
//
// It can be done again until something was ordered: after a double click, after
// a failure halfway, or in another browser, because many chat programs open a
// link in a browser of their own.
func (s *Shop) TakeOver(ctx context.Context, from, version, into string) error {
	b, err := s.AgentCart(ctx, from)
	taken := b.Cart
	switch {
	case err != nil:
		return err
	case b.State != Open && b.State != Taken:
		return problem(CartClosed, "This list was already ordered or canceled.")
	case b.By == into:
	case b.Version != version:
		return problem(Changed, "The list has changed in the meantime. Look at it again.")
	default:
		taken.State, taken.By, taken.Until, taken.Lines = Taken, into, oneMoreDay(), nil
		for _, i := range b.Items {
			if i.Product.Stock > 0 {
				taken.Lines = append(taken.Lines, Line{Product: i.Product.ID, Quantity: min(i.Quantity, i.Product.Stock)})
			}
		}
		if len(taken.Lines) == 0 {
			return problem(CartEmpty, "There is nothing on this list that can be bought.")
		}
		if _, err := s.Carts.SaveCart(ctx, taken); KindOf(err) == Changed {
			return problem(Changed, "The list has changed in the meantime. Look at it again.")
		} else if err != nil {
			return err
		}
	}
	return s.change(ctx, into, func(c *Cart) error {
		again := slices.Contains(c.From, from)
		for _, i := range b.Items {
			have, quantity := c.quantity(i.Product.ID), i.Quantity
			if !again { // otherwise only what was taken out since then comes back
				quantity += have
			}
			if err := c.set(i.Product.ID, max(have, min(quantity, i.Product.Stock, MaxQuantity))); err != nil {
				return err
			}
		}
		if !again {
			// The cart remembers the last lists only, or it would grow without end.
			c.From = append(slices.Clone(c.From[max(0, len(c.From)-MaxLines+1):]), from)
		}
		return nil
	})
}

func noCart() *Problem {
	return problem(NotFound, "There is no such cart. It may have expired. Create a new one.")
}
