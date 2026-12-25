package web

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/junior/mushop-api/internal/shop"
)

// Route is one call that the program answers. The patterns are those of
// http.ServeMux.
type Route struct {
	Pattern string
	Handler Handler
}

// Handler answers a request, or returns why it did not. Every error becomes an
// answer in one place, here.
type Handler func(w http.ResponseWriter, r *http.Request) error

func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Problem(w, r, err)
	}
}

// Status is the HTTP status for each kind of problem.
var Status = map[shop.Kind]int{
	shop.Invalid:     http.StatusBadRequest,
	shop.NotFound:    http.StatusNotFound,
	shop.SignedOut:   http.StatusUnauthorized,
	shop.WrongLogin:  http.StatusUnauthorized,
	shop.NameTaken:   http.StatusConflict,
	shop.CartEmpty:   http.StatusConflict,
	shop.CartClosed:  http.StatusConflict,
	shop.Changed:     http.StatusConflict,
	shop.SoldOut:     http.StatusConflict,
	shop.CardRefused: http.StatusPaymentRequired,
	shop.Unavailable: http.StatusServiceUnavailable,
}

// JSON writes an answer.
func JSON(w http.ResponseWriter, code int, v any) error {
	data, err := json.Marshal(v, json.Deterministic(true))
	if err != nil {
		return err
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(code)
	w.Write(data) // this fails only if the caller is gone
	return nil
}

// Picture sends a picture and closes it.
func Picture(w http.ResponseWriter, i shop.Image) error {
	defer i.Body.Close()
	if i.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(i.Size, 10))
	}
	if _, err := io.Copy(w, i.Body); err != nil {
		panic(http.ErrAbortHandler) // only a broken connection says that the rest is missing
	}
	return nil
}

// ForAll writes JSON that is the same for everybody. Whoever still has it
// learns that it is still true, and does not get it again.
func ForAll(w http.ResponseWriter, r *http.Request, cacheControl string, data []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", cacheControl)
	h.Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(data)))
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// details are problem details (RFC 9457). The storefront shows the text in
// "message", and the shop itself reads "kind" when a service answers.
type details struct {
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
	shop.Problem
}

// Problem writes an error. Whoever asked gets a sentence, and the log gets the
// reason.
//
// A 401 has no WWW-Authenticate header, although HTTP asks for one: browsers
// would open their own password window on every page of the shop.
func Problem(w http.ResponseWriter, r *http.Request, err error) {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		Refuse(w, http.StatusRequestEntityTooLarge, "The request is too large.")
		return
	}
	p, ok := errors.AsType[*shop.Problem](err)
	if !ok {
		p = &shop.Problem{Message: "Something went wrong in the shop. Try again.", Cause: err}
	}
	if p.Cause != nil && r.Context().Err() == nil { // that somebody has left says nothing about the shop
		slog.WarnContext(r.Context(), "a request failed", "problem", p.Kind, "error", p.Cause)
	}
	if p.Kind == shop.Unavailable {
		w.Header().Set("Retry-After", "5")
	}
	refuse(w, cmp.Or(Status[p.Kind], http.StatusInternalServerError), *p)
}

// Refuse writes a refusal that has nothing to do with the rules of the shop.
func Refuse(w http.ResponseWriter, code int, message string) {
	refuse(w, code, shop.Problem{Message: message})
}

func refuse(w http.ResponseWriter, code int, p shop.Problem) {
	h := w.Header()
	h.Del("ETag")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "application/problem+json")
	JSON(w, code, details{Title: http.StatusText(code), Status: code, Detail: p.Message, Problem: p})
}

// Body returns the body of a request.
func Body(r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(r.Body)
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); err != nil && !tooLarge {
		err = &shop.Problem{Kind: shop.Invalid, Message: "The request was cut off."}
	}
	return data, err
}

// Read reads the JSON body of a request into v. What was sent is not repeated
// in the error, because it can be a password.
func Read(r *http.Request, v any) error {
	data, err := Body(r)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return &shop.Problem{Kind: shop.Invalid, Message: "The request is not the JSON that belongs here."}
	}
	return nil
}
