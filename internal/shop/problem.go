package shop

import "errors"

// Problem is a refusal that the caller can do something about. Each door turns
// it into the form of its protocol.
type Problem struct {
	Kind    Kind   `json:"kind,omitzero"`
	Message string `json:"message"`          // a sentence for whoever asked
	Product string `json:"product,omitzero"` // the product it is about, if it is about one
	Cause   error  `json:"-"`                // for the log only
}

// Kind says what sort of problem it is.
type Kind string

// The kinds of problems.
const (
	Invalid     Kind = "invalid"      // something is missing or wrong in the request
	NotFound    Kind = "not-found"    // it does not exist, or it belongs to somebody else
	SignedOut   Kind = "signed-out"   // nobody is signed in
	WrongLogin  Kind = "wrong-login"  // name and password do not match
	NameTaken   Kind = "name-taken"   // somebody else has this user name
	CartEmpty   Kind = "cart-empty"   // there is nothing to order
	CartClosed  Kind = "cart-closed"  // the cart was ordered, taken over or canceled
	Changed     Kind = "changed"      // it is no longer what the caller has read
	SoldOut     Kind = "sold-out"     // less in stock than wanted
	CardRefused Kind = "card-refused" // the made-up payment failed
	Unavailable Kind = "unavailable"  // a service behind the shop does not answer
)

func (p *Problem) Error() string { return p.Message }

func (p *Problem) Unwrap() error { return p.Cause }

// KindOf returns the kind of a problem, or an empty one for any other error.
func KindOf(err error) Kind {
	if p, ok := errors.AsType[*Problem](err); ok {
		return p.Kind
	}
	return ""
}

func problem(k Kind, message string) *Problem { return &Problem{Kind: k, Message: message} }
