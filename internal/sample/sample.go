// Package sample is a whole shop in memory: made-up products with drawings,
// and carts, customers and orders that are gone after a restart.
//
// Everything has an upper limit, because everything comes from strangers.
package sample

import (
	"time"

	"github.com/junior/mushop-api/internal/shop"
)

// How many carts, customers and orders the shop remembers, and for how long
// after their last use. All together need less than 100 MB.
const (
	most     = 5_000
	lifetime = 72 * time.Hour
)

// New returns a shop in which every part is sample data.
func New() *shop.Shop {
	return &shop.Shop{
		Catalogue: NewCatalogue(),
		Carts:     NewCarts(),
		Customers: NewCustomers(),
		Orders:    NewOrders(),
	}
}
