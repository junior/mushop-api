package shop

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
)

// Upper limits of a cart.
const (
	MaxQuantity = 99 // of one product
	MaxLines    = 50
)

// Shipping costs the same for every order and is free for very large ones.
const (
	ShippingCost     Cents = 4_99
	freeShippingFrom Cents = 10_000_00
)

// The id of a cart says whose it is. An agent can reach no cart of a person,
// even if it learns the id.
const (
	personCart = "p_"
	agentCart  = "a_"
)

// NewCartID returns an id for the cart of a person in the shop.
func NewCartID() string { return personCart + rand.Text() }

// PricedCart is a cart together with what the catalogue says about its products.
type PricedCart struct {
	Cart
	Items []Item
	Sums  Sums
}

// PricedCart returns a cart with its products and prices.
func (s *Shop) PricedCart(ctx context.Context, id string) (PricedCart, error) {
	c, err := s.Carts.Cart(ctx, id)
	if err != nil {
		return PricedCart{}, err
	}
	return s.price(ctx, c)
}

// AddToCart puts some of a product into a cart, on top of what is there.
func (s *Shop) AddToCart(ctx context.Context, id, product string, quantity int) error {
	if quantity < 1 || quantity > MaxQuantity {
		return wrongQuantity(product)
	}
	if _, err := s.Product(ctx, product); err != nil {
		return err
	}
	return s.change(ctx, id, func(c *Cart) error { return c.add(product, quantity) })
}

// SetQuantity says how many of a product are in a cart. 0 takes it out.
func (s *Shop) SetQuantity(ctx context.Context, id, product string, quantity int) error {
	if quantity < 0 || quantity > MaxQuantity {
		return wrongQuantity(product)
	}
	return s.change(ctx, id, func(c *Cart) error {
		if quantity > 0 && c.quantity(product) == 0 {
			if _, err := s.Product(ctx, product); err != nil {
				return err
			}
		}
		return c.set(product, quantity)
	})
}

// EmptyCart takes everything out of a cart.
func (s *Shop) EmptyCart(ctx context.Context, id string) error {
	return s.change(ctx, id, func(c *Cart) error { c.Lines, c.From = nil, nil; return nil })
}

// set changes one line, or adds or removes it.
func (c *Cart) set(product string, quantity int) error {
	i := slices.IndexFunc(c.Lines, func(l Line) bool { return l.Product == product })
	switch {
	case quantity == 0 && i >= 0:
		c.Lines = slices.Delete(c.Lines, i, i+1)
	case quantity == 0:
	case i >= 0:
		c.Lines[i].Quantity = quantity
	case len(c.Lines) == MaxLines:
		return problem(Invalid, fmt.Sprintf("A cart holds at most %d different products.", MaxLines))
	default:
		c.Lines = append(c.Lines, Line{Product: product, Quantity: quantity})
	}
	return nil
}

// add puts more of a product on top of what is there, up to the limit.
func (c *Cart) add(product string, quantity int) error {
	return c.set(product, min(c.quantity(product)+quantity, MaxQuantity))
}

func (c *Cart) quantity(product string) int {
	for _, l := range c.Lines {
		if l.Product == product {
			return l.Quantity
		}
	}
	return 0
}

// change reads a cart, lets f change it and saves it. If somebody else saved
// it in the meantime, it starts again, so f can run more than once.
func (s *Shop) change(ctx context.Context, id string, f func(*Cart) error) error {
	for range 5 {
		c, err := s.Carts.Cart(ctx, id)
		if err != nil {
			return err
		}
		if c.State != Open {
			return problem(CartClosed, "This cart is closed. Start a new one.")
		}
		c.Lines = slices.Clone(c.Lines)
		if err := f(&c); err != nil {
			return err
		}
		if _, err = s.Carts.SaveCart(ctx, c); KindOf(err) != Changed {
			return err
		}
	}
	return problem(Unavailable, "The cart is being changed from several places at once. Try again.")
}

// price looks up the products of a cart. A product that the catalogue no
// longer knows is left out.
func (s *Shop) price(ctx context.Context, c Cart) (PricedCart, error) {
	b := PricedCart{Cart: c}
	if len(c.Lines) == 0 {
		return b, nil
	}
	ids := make([]string, len(c.Lines))
	for i, l := range c.Lines {
		ids[i] = l.Product
	}
	products, err := s.Lookup(ctx, ids)
	if err != nil {
		return PricedCart{}, err
	}
	for _, l := range c.Lines {
		i := slices.IndexFunc(products, func(p Product) bool { return p.ID == l.Product })
		if i < 0 {
			continue
		}
		p := products[i]
		b.Items = append(b.Items, Item{Product: p, Quantity: l.Quantity, Total: p.Price * Cents(l.Quantity)})
	}
	b.Sums = sum(b.Items)
	return b, nil
}

// sum is the only place where amounts are added up.
func sum(items []Item) Sums {
	var t Sums
	for _, i := range items {
		t.Subtotal += i.Total
	}
	if t.Subtotal > 0 && t.Subtotal < freeShippingFrom {
		t.Shipping = ShippingCost
	}
	t.Total = t.Subtotal + t.Shipping
	return t
}

func wrongQuantity(product string) *Problem {
	return &Problem{
		Kind:    Invalid,
		Message: fmt.Sprintf("Choose a quantity from 1 to %d. More of one product is unavailable.", MaxQuantity),
		Product: product,
	}
}

// tidy checks the quantities and puts lines for the same product together.
func tidy(lines []Line) ([]Line, error) {
	var c Cart
	for _, l := range lines {
		have := c.quantity(l.Product)
		if l.Quantity < 1 || l.Quantity > MaxQuantity-have {
			return nil, wrongQuantity(l.Product)
		}
		if err := c.set(l.Product, have+l.Quantity); err != nil {
			return nil, err
		}
	}
	return c.Lines, nil
}
