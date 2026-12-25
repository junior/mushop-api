package storefront

import (
	"encoding/json/jsontext"
	"fmt"

	"github.com/junior/mushop-api/internal/shop"
)

// dollars is an amount as the storefront wants it: a number like 18.50.
type dollars shop.Cents

func (d dollars) MarshalJSONTo(enc *jsontext.Encoder) error {
	return enc.WriteValue(fmt.Appendf(nil, "%.2f", float64(d)/100))
}

// text is a field of a form. A number is fine as well.
type text string

func (t *text) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	token, err := dec.ReadToken()
	if err != nil {
		return err
	}
	switch token.Kind() {
	case '"', '0':
		*t = text(token.String())
		return nil
	}
	return fmt.Errorf("a text was expected, not %v", token.Kind())
}

type product struct {
	ID          string   `json:"id"`
	Brand       string   `json:"brand"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Weight      string   `json:"weight,omitzero"`
	Size        string   `json:"product_size,omitzero"`
	Colors      string   `json:"colors,omitzero"`
	Quantity    int      `json:"qty"`
	Price       dollars  `json:"price"`
	Images      []string `json:"imageUrl"`
	Categories  []string `json:"category"`
}

func toProduct(p shop.Product) product {
	return product{
		ID: p.ID, Brand: p.Brand, Title: p.Title, Description: p.Description,
		Weight: p.Weight, Size: p.Size, Colors: p.Colors,
		Quantity: p.Stock, Price: dollars(p.Price), Images: p.Images, Categories: p.Categories,
	}
}

type line struct {
	ID       string  `json:"id"`
	Product  string  `json:"itemId"`
	Quantity int     `json:"quantity"`
	Price    dollars `json:"unitPrice"`
}

func toLines(items []shop.Item) []line {
	list := make([]line, 0, len(items))
	for _, i := range items {
		list = append(list, line{i.Product.ID, i.Product.ID, i.Quantity, dollars(i.Product.Price)})
	}
	return list
}

type user struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
}

func toUser(c shop.Customer) user { return user{c.ID, c.Username, c.FirstName, c.LastName, c.Email} }

// A customer has one address and one card, so their ids need not say which.
type address struct {
	ID       string `json:"id"`
	Number   string `json:"number"`
	Street   string `json:"street"`
	City     string `json:"city"`
	Postcode string `json:"postcode"`
	Country  string `json:"country"`
}

func toAddress(a shop.Address) address {
	return address{"address", a.Number, a.Street, a.City, a.Postcode, a.Country}
}

type card struct {
	ID      string `json:"id"`
	Last    string `json:"number"`
	Number  string `json:"longNum"`
	Expires string `json:"expires"`
}

func toCard(c shop.Card) card {
	return card{"card", c.LastFour, "************" + c.LastFour, c.Expires}
}

type order struct {
	ID       string    `json:"id"`
	Date     string    `json:"orderDate"`
	Total    dollars   `json:"total"`
	Customer user      `json:"customer"`
	Address  address   `json:"address"`
	Card     card      `json:"card"`
	Items    []line    `json:"items"`
	Shipment *shipment `json:"shipment"` // null while the order is being packed
}

type shipment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func toOrder(o shop.Order) order {
	out := order{
		ID: o.ID,
		// The storefront cuts the text at the first full stop.
		Date:     o.Placed.UTC().Format("2006-01-02T15:04:05.000Z"),
		Total:    dollars(o.Sums.Total),
		Customer: toUser(o.Customer),
		Items:    toLines(o.Items),
	}
	if o.Customer.Address != nil {
		out.Address = toAddress(*o.Customer.Address)
	}
	if o.Customer.Card != nil {
		out.Card = toCard(*o.Customer.Card)
	}
	if o.Shipped {
		out.Shipment = &shipment{ID: o.ID, Name: "Sample parcel"}
	}
	return out
}
