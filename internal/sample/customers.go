package sample

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/junior/mushop-api/internal/bounded"
	"github.com/junior/mushop-api/internal/shop"
)

// Customers keeps the people who have registered, in memory.
type Customers struct {
	mu     sync.Mutex // held while a name is checked and taken
	people *bounded.Map[person]
	hashes chan struct{} // limits how many passwords are hashed at once
}

type person struct {
	shop.Customer
	salt, hash []byte
}

// NewCustomers returns an empty list.
func NewCustomers() *Customers {
	return &Customers{
		people: bounded.New[person](most, lifetime),
		hashes: make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2)),
	}
}

// Guest is the sample customer. Whoever signs in with this name can order
// without typing an address. Each sign-in gives a copy of its own, so nobody
// sees what somebody else has ordered.
var Guest = shop.Login{Username: "coolcat", Password: "coolcat"}

func newGuest() shop.Customer {
	return shop.Customer{
		ID: "c_" + rand.Text(), Username: Guest.Username, FirstName: "One", LastName: "Cool Cat", Email: "coolcat@example.com",
		Address: &shop.Address{Number: "9", Street: "Lives Lane", City: "Purrville", Postcode: "12345", Country: "USA"},
		Card:    &shop.Card{LastFour: "1111", Expires: "12/30"},
	}
}

// Register adds a customer.
func (s *Customers) Register(ctx context.Context, n shop.NewCustomer) (shop.Customer, error) {
	if _, taken := s.byName(n.Username); taken || strings.EqualFold(n.Username, Guest.Username) {
		return shop.Customer{}, nameTaken()
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := s.hash(ctx, n.Password, salt)
	if err != nil {
		return shop.Customer{}, err
	}
	p := person{
		ID: "c_" + rand.Text(), Username: n.Username, FirstName: n.FirstName, LastName: n.LastName, Email: n.Email,
		salt: salt, hash: hash,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.byName(n.Username); taken {
		return shop.Customer{}, nameTaken()
	}
	s.people.Put(p.ID, p)
	return p.Customer, nil
}

// SignIn returns the customer with this name and password.
func (s *Customers) SignIn(ctx context.Context, l shop.Login) (shop.Customer, error) {
	if strings.EqualFold(l.Username, Guest.Username) && l.Password == Guest.Password {
		p := person{Customer: newGuest()}
		s.people.Put(p.ID, p)
		return p.Customer, nil
	}
	// An unknown name takes as long as a wrong password.
	p, found := s.byName(l.Username)
	if !found {
		p.salt, p.hash = make([]byte, 16), make([]byte, sha512.Size)
	}
	hash, err := s.hash(ctx, l.Password, p.salt)
	if err != nil {
		return shop.Customer{}, err
	}
	if subtle.ConstantTimeCompare(hash, p.hash) != 1 || !found {
		return shop.Customer{}, &shop.Problem{Kind: shop.WrongLogin, Message: "This user name and password do not match."}
	}
	return s.Customer(ctx, p.ID)
}

// Customer returns the customer with this id.
func (s *Customers) Customer(_ context.Context, id string) (shop.Customer, error) {
	p, ok := s.people.Get(id)
	if !ok {
		return shop.Customer{}, noCustomer()
	}
	return p.Customer, nil
}

// SetAddress replaces the address of a customer.
func (s *Customers) SetAddress(_ context.Context, id string, a *shop.Address) (shop.Customer, error) {
	return s.change(id, func(p *person) { p.Address = a })
}

// SetCard replaces the card of a customer.
func (s *Customers) SetCard(_ context.Context, id string, c *shop.Card) (shop.Customer, error) {
	return s.change(id, func(p *person) { p.Card = c })
}

func (s *Customers) change(id string, f func(*person)) (shop.Customer, error) {
	p, err := s.people.Change(id, func(p person, found bool) (person, error) {
		if !found {
			return p, noCustomer()
		}
		f(&p)
		return p, nil
	})
	return p.Customer, err
}

func (s *Customers) byName(name string) (person, bool) {
	found := s.people.Find(func(p person) bool { return strings.EqualFold(p.Username, name) })
	if len(found) == 0 {
		return person{}, false
	}
	return found[0], true
}

// hash is slow on purpose. The number of rounds is what OWASP asks for.
func (s *Customers) hash(ctx context.Context, password string, salt []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	select {
	case s.hashes <- struct{}{}:
		defer func() { <-s.hashes }()
	case <-ctx.Done():
		return nil, &shop.Problem{Kind: shop.Unavailable, Message: "Too many people are signing in. Try again in a moment.", Cause: ctx.Err()}
	}
	return pbkdf2.Key(sha512.New, password, salt, 220_000, sha512.Size)
}

func nameTaken() error {
	return &shop.Problem{Kind: shop.NameTaken, Message: "This user name is taken. Sign in with it, or choose another one."}
}

func noCustomer() error {
	return &shop.Problem{Kind: shop.SignedOut, Message: "Sign in again. This shop forgets its customers when it restarts."}
}
