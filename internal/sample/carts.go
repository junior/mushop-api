package sample

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"github.com/junior/mushop-api/internal/bounded"
	"github.com/junior/mushop-api/internal/shop"
)

// Carts keeps carts in memory. Agents have a store of their own, so that they
// cannot push out the carts of people.
type Carts struct{ people, agents *bounded.Map[shop.Cart] }

// NewCarts returns an empty store.
func NewCarts() *Carts {
	return &Carts{people: bounded.New[shop.Cart](most, lifetime), agents: bounded.New[shop.Cart](most, lifetime)}
}

func (s *Carts) store(id string) *bounded.Map[shop.Cart] {
	if strings.HasPrefix(id, "a_") {
		return s.agents
	}
	return s.people
}

// Cart returns a cart, or an empty one.
func (s *Carts) Cart(_ context.Context, id string) (shop.Cart, error) {
	c, ok := s.store(id).Get(id)
	if !ok {
		return shop.Cart{ID: id}, nil
	}
	return clone(c), nil
}

// SaveCart stores the whole cart, unless it has changed since it was read.
func (s *Carts) SaveCart(_ context.Context, c shop.Cart) (shop.Cart, error) {
	saved, err := s.store(c.ID).Change(c.ID, func(have shop.Cart, _ bool) (shop.Cart, error) {
		if have.Version != c.Version {
			return have, &shop.Problem{Kind: shop.Changed, Message: "The cart has changed since it was read."}
		}
		c.Version = rand.Text()
		return clone(c), nil
	})
	return clone(saved), err
}

// clone makes a copy that shares nothing with the cart in the store.
func clone(c shop.Cart) shop.Cart {
	c.Lines, c.From = slices.Clone(c.Lines), slices.Clone(c.From)
	return c
}
