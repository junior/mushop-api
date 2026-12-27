package shop

import (
	"context"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Register makes a new customer.
func (s *Shop) Register(ctx context.Context, n NewCustomer) (Customer, error) {
	fields := []field{
		{"user name", &n.Username, 64, true},
		{"first name", &n.FirstName, 64, true},
		{"last name", &n.LastName, 64, true},
		{"e-mail address", &n.Email, 254, false},
	}
	if err := check(fields); err != nil {
		return Customer{}, err
	}
	switch {
	case strings.ContainsRune(n.Username, ':'):
		// A browser signs in with "name:password", and the first colon ends the name.
		return Customer{}, problem(Invalid, "A user name must not contain a colon.")
	case n.Password == "" || utf8.RuneCountInString(n.Password) > 256:
		return Customer{}, problem(Invalid, "Choose a password with 1 to 256 characters.")
	}
	return s.Customers.Register(ctx, n)
}

// SetAddress stores where the orders of a customer go.
func (s *Shop) SetAddress(ctx context.Context, customer string, a Address) (Customer, error) {
	fields := []field{
		{"house number", &a.Number, 16, true},
		{"street", &a.Street, 128, true},
		{"city", &a.City, 64, true},
		{"postal code", &a.Postcode, 16, true},
		{"country", &a.Country, 64, true},
	}
	if err := check(fields); err != nil {
		return Customer{}, err
	}
	return s.Customers.SetAddress(ctx, customer, &a)
}

// SetCard stores the last four digits of a card. The number goes no further.
// Any text will do, because nobody should type a real one into a demo.
func (s *Shop) SetCard(ctx context.Context, customer, number, expires string) (Customer, error) {
	digits := "0000" + strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, number)
	if err := check([]field{{"expiry date", &expires, 7, true}}); err != nil { // 12/2030, and too short for the number
		return Customer{}, err
	}
	return s.Customers.SetCard(ctx, customer, &Card{LastFour: digits[len(digits)-4:], Expires: expires})
}

// Subscribe checks an address for the newsletter. No newsletter exists, so
// nobody keeps the address.
func (s *Shop) Subscribe(email string) error {
	if email = strings.TrimSpace(email); !isEmail(email) {
		return problem(Invalid, "This is not an e-mail address.")
	}
	return nil
}

type field struct {
	name     string
	value    *string
	max      int
	required bool
}

// check trims what was typed into a form and refuses what cannot be stored.
func check(fields []field) error {
	for _, f := range fields {
		*f.value = strings.TrimSpace(*f.value)
		switch {
		case *f.value == "" && f.required:
			return problem(Invalid, "Enter the "+f.name+".")
		case utf8.RuneCountInString(*f.value) > f.max:
			return problem(Invalid, "The "+f.name+" is too long.")
		case !utf8.ValidString(*f.value) || strings.ContainsFunc(*f.value, unicode.IsControl):
			return problem(Invalid, "The "+f.name+" has characters that cannot be stored.")
		}
	}
	return nil
}

func isEmail(s string) bool {
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254
}
