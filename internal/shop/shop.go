// Package shop holds the rules of the shop: what is in a cart, what it costs,
// and what has to be true before an order is placed.
//
// It knows nothing about HTTP or about any protocol. The packages that talk to
// browsers and agents call it, and it calls the four parts of the shop. Each
// part is either sample data or a service.
package shop

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Shop is the four parts of a shop with the rules that hold them together.
type Shop struct {
	Catalogue Catalogue
	Carts     Carts
	Customers Customers
	Orders    Orders
}

// Catalogue is the part that knows the products.
type Catalogue interface {
	// Search returns the products that match, the best match first.
	Search(ctx context.Context, q Query) (Page, error)
	// Lookup returns the products with these ids, all of them at once. An id
	// that does not exist is left out.
	Lookup(ctx context.Context, ids []string) ([]Product, error)
	// Image returns a picture of a product. The caller closes it.
	Image(ctx context.Context, name string) (Image, error)
}

// Carts is the part that keeps what people and agents have picked.
type Carts interface {
	// Cart returns a cart. One that was never saved is empty and has no version.
	Cart(ctx context.Context, id string) (Cart, error)
	// SaveCart stores the whole cart and returns it with a new version, which no
	// cart ever had before. If somebody else saved it since it was read, the
	// problem is Changed.
	SaveCart(ctx context.Context, c Cart) (Cart, error)
}

// Customers is the part that knows who may sign in.
type Customers interface {
	Register(ctx context.Context, n NewCustomer) (Customer, error)
	SignIn(ctx context.Context, l Login) (Customer, error)
	Customer(ctx context.Context, id string) (Customer, error)
	// SetAddress and SetCard replace what is stored. Nil removes it.
	SetAddress(ctx context.Context, id string, a *Address) (Customer, error)
	SetCard(ctx context.Context, id string, c *Card) (Customer, error)
}

// Orders is the part that takes the payment, keeps the orders and ships them.
type Orders interface {
	// Place stores an order. A cart can be ordered once: for a cart that was
	// already ordered it returns the order that exists.
	Place(ctx context.Context, n NewOrder) (Order, error)
	Order(ctx context.Context, id string) (Order, error)
	// OrdersOf returns the orders of a customer, the newest first.
	OrdersOf(ctx context.Context, customer string) ([]Order, error)
}

// The JSON names below are the contract with the services. What the storefront
// and the agents get has its own form, in the packages for them.

// Cents is an amount of money in US cents.
type Cents int64

// Dollars writes an amount for people, like $7.50 or $1,234.50.
func (c Cents) Dollars() string {
	whole := strconv.Itoa(int(c / 100))
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	return fmt.Sprintf("$%s.%02d", whole, c%100)
}

// Currency is the only one this shop knows.
const Currency = "USD"

// Product is something that the shop sells.
type Product struct {
	ID          string   `json:"id"`
	Brand       string   `json:"brand"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Price       Cents    `json:"price"`
	Stock       int      `json:"stock"` // 0 is sold out
	Categories  []string `json:"categories"`
	Images      []string `json:"images"` // names for Catalogue.Image, the first one is the main picture
	Weight      string   `json:"weight,omitzero"`
	Size        string   `json:"size,omitzero"`
	Colors      string   `json:"colors,omitzero"`
}

// Query says which products are wanted. Its zero value means all of them.
type Query struct {
	Words      string
	Categories []string // products in any of them
	Min        Cents
	Max        *Cents // nil is no limit
	Limit      int    // 0 is no limit
	Cursor     string // Page.Next of the page before
}

// Page is a part of a list of products.
type Page struct {
	Products []Product `json:"products"`
	Next     string    `json:"next,omitzero"` // the Cursor for the next page, empty on the last one
	Total    int       `json:"total"`         // how many products match on all pages
}

// Image is a picture.
type Image struct {
	Size int64 // 0 if it is not known
	Body io.ReadCloser
}

// Cart is what somebody has picked. It holds no prices, because the catalogue
// has them.
type Cart struct {
	ID      string   `json:"id"`
	Version string   `json:"version,omitzero"` // empty if it was never saved
	Lines   []Line   `json:"lines"`
	State   State    `json:"state,omitzero"`
	Order   string   `json:"order,omitzero"` // the order that came out of it
	From    []string `json:"from,omitempty"` // in the cart of a person: the carts of agents that went into it

	// Only in the cart of an agent.
	By    string    `json:"by,omitzero"`    // the cart of the person who took it
	Until time.Time `json:"until,omitzero"` // when it ends
}

// Line is one product in a cart.
type Line struct {
	Product  string `json:"product"`
	Quantity int    `json:"quantity"`
}

// State says what became of a cart.
type State string

// Only an open cart can be changed.
const (
	Open     State = ""
	Taken    State = "taken" // a person has put it into their own cart
	Canceled State = "canceled"
	Ordered  State = "ordered"
)

// NewCustomer is what somebody types to register.
type NewCustomer struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
}

// Login is what somebody types to sign in.
type Login struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Customer is somebody who can sign in.
type Customer struct {
	ID        string   `json:"id"`
	Username  string   `json:"username"`
	FirstName string   `json:"firstName"`
	LastName  string   `json:"lastName"`
	Email     string   `json:"email"`
	Address   *Address `json:"address,omitzero"`
	Card      *Card    `json:"card,omitzero"`
}

// Address is where an order goes.
type Address struct {
	Number   string `json:"number"`
	Street   string `json:"street"`
	City     string `json:"city"`
	Postcode string `json:"postcode"`
	Country  string `json:"country"`
}

// Card is a made-up payment card. There is no place for its full number.
type Card struct {
	LastFour string `json:"lastFour"`
	Expires  string `json:"expires"`
}

// Item is one product in a priced cart or in an order.
type Item struct {
	Product  Product `json:"product"`
	Quantity int     `json:"quantity"`
	Total    Cents   `json:"total"`
}

// Sums is what a cart costs.
type Sums struct {
	Subtotal Cents `json:"subtotal"`
	Shipping Cents `json:"shipping"`
	Total    Cents `json:"total"`
}

// NewOrder is an order before it is placed.
type NewOrder struct {
	Cart     string   `json:"cart"`
	Customer Customer `json:"customer"`
	Items    []Item   `json:"items"`
	Sums     Sums     `json:"sums"`
}

// Order is an order that was placed.
type Order struct {
	ID string `json:"id"`
	NewOrder
	Placed  time.Time `json:"placed"`
	Shipped bool      `json:"shipped"`
}
