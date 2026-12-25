// Package web holds what every door of the shop needs: who the visitor is, how
// a problem looks as an HTTP answer, and the limits.
package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// signedIn is how long somebody stays signed in. The server keeps no list of
// who is signed in, so this is also how long a copied cookie works.
const signedIn = 12 * time.Hour

// remembered is how long a browser keeps the cookie with the cart. It counts
// from the first visit, so it is much longer than a cart is kept.
const remembered = 365 * 24 * time.Hour

// Visitor is a person with a browser.
type Visitor struct {
	Cart     string
	Customer string    // empty if nobody is signed in
	Until    time.Time // when the sign-in ends
}

// Visitors reads and writes the cookie of the shop. The cookie holds the ids of
// the visitor's cart and account, and a signature, so that nobody can make one
// up. Nothing about visitors is kept in the program.
type Visitors struct {
	key    []byte
	secure bool
}

// NewVisitors returns a reader and writer of cookies. Secure is for a shop that
// people open with https.
func NewVisitors(secret []byte, secure bool) *Visitors {
	key := hmac.New(sha256.New, secret)
	key.Write([]byte("mushop visitor cookie 1"))
	return &Visitors{key: key.Sum(nil), secure: secure}
}

func (v *Visitors) name() string {
	if v.secure {
		return "__Host-mushop"
	}
	return "mushop"
}

// Read returns who sent a request. Somebody without a valid cookie is a new
// visitor with an empty Cart.
func (v *Visitors) Read(r *http.Request) Visitor {
	c, err := r.Cookie(v.name())
	if err != nil {
		return Visitor{}
	}
	parts := strings.Split(c.Value, ".")
	if len(parts) != 4 || !hmac.Equal([]byte(parts[3]), []byte(v.sign(strings.Join(parts[:3], ".")))) {
		return Visitor{}
	}
	who := Visitor{Cart: parts[0]}
	if until, err := strconv.ParseInt(parts[2], 10, 64); err == nil && time.Now().Unix() < until {
		who.Customer, who.Until = parts[1], time.Unix(until, 0)
	}
	return who
}

// Write gives the visitor a cookie. It has to be called before the answer.
func (v *Visitors) Write(w http.ResponseWriter, who Visitor) {
	text := who.Cart + "." + who.Customer + "." + strconv.FormatInt(who.Until.Unix(), 10)
	v.set(w, text+"."+v.sign(text), int(remembered/time.Second))
}

// Forget takes the cookie away. The next person at this computer finds neither
// the account nor the cart.
func (v *Visitors) Forget(w http.ResponseWriter) { v.set(w, "", -1) }

func (v *Visitors) set(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     v.name(),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   v.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// SignIn returns the visitor as somebody who is signed in from now on.
func (who Visitor) SignIn(customer string) Visitor {
	who.Customer, who.Until = customer, time.Now().Add(signedIn)
	return who
}

func (v *Visitors) sign(text string) string {
	mac := hmac.New(sha256.New, v.key)
	mac.Write([]byte(text))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
