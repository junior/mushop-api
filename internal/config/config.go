// Package config reads the settings of the program from its environment.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Parts are the parts of the shop that a service can answer.
var Parts = []string{"catalogue", "cart", "customer", "order"}

// Config holds the settings.
type Config struct {
	Listen     string              // address of the port for everybody
	OpsListen  string              // address of the port for health and metrics
	PublicURL  *url.URL            // where people reach the shop, nil if it was not set
	Secret     []byte              // signs the cookies, nil if it was not set
	Storefront *url.URL            // the web server with the pages, nil if there is none
	Services   map[string]*url.URL // the parts that a service answers
	Products   string              // a folder with other sample products, empty for our own
	Helper     *url.URL            // the agent behind the shop's helper, nil for the scripted one
	NoHelper   bool                // whether the shop has no helper at all
	HelperRuns int                 // how many questions a day the agent gets
	Serve      string              // "shop", or the one part that this copy plays
}

// Read checks every setting. The error names all that are wrong, not only the
// first one, and never their values: somebody may have mixed up a password.
func Read(env func(string) string) (Config, error) {
	c := Config{
		Listen:     cmp.Or(env("MUSHOP_LISTEN"), "localhost:8080"), // the image opens both ports for everybody
		OpsListen:  cmp.Or(env("MUSHOP_OPS_LISTEN"), "localhost:8081"),
		Services:   map[string]*url.URL{},
		Products:   env("MUSHOP_PRODUCTS"),
		HelperRuns: 200,
		Serve:      cmp.Or(env("MUSHOP_SERVE"), "shop"),
	}
	var wrong []error
	complain := func(name, format string, a ...any) {
		wrong = append(wrong, fmt.Errorf(name+" "+format, a...))
	}
	address := func(name string) *url.URL {
		value := env(name)
		if value == "" || value == "sample" {
			return nil
		}
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			other := map[string]string{"MUSHOP_HELPER": "none, sample, or "}[name]
			complain(name, "must be %san address like http://name:8080, without a user, a query or a fragment", other)
			return nil
		}
		// As a browser writes it, because the shop compares the two.
		u.Host = strings.TrimSuffix(strings.ToLower(u.Host), map[string]string{"http": ":80", "https": ":443"}[u.Scheme])
		if name != "MUSHOP_HELPER" { // the agent is asked at this very address, the others get a path behind it
			u.Path = strings.TrimSuffix(u.Path, "/")
		}
		return u
	}
	if c.PublicURL = address("MUSHOP_PUBLIC_URL"); c.PublicURL != nil && c.PublicURL.Path != "" {
		complain("MUSHOP_PUBLIC_URL", "must not have a path: the shop has to be at the top of its address")
	}
	if c.PublicURL != nil && strings.ContainsFunc(c.PublicURL.Host, func(r rune) bool { return r > unicode.MaxASCII }) {
		complain("MUSHOP_PUBLIC_URL", "must have the name of the shop as browsers send it, with xn-- in it")
	}
	c.Storefront = address("MUSHOP_STOREFRONT")
	for _, part := range Parts {
		if u := address("MUSHOP_" + strings.ToUpper(part)); u != nil {
			c.Services[part] = u
		}
	}
	if c.NoHelper = env("MUSHOP_HELPER") == "none"; !c.NoHelper {
		c.Helper = address("MUSHOP_HELPER")
	}
	if s := env("MUSHOP_HELPER_RUNS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			complain("MUSHOP_HELPER_RUNS", "must be a whole number from 0 on: how many questions a day the agent gets")
		}
		c.HelperRuns = n
	}
	if s := env("MUSHOP_SECRET"); s != "" {
		if len(s) < 32 {
			complain("MUSHOP_SECRET", "is too short: use at least 32 random characters, for example from: openssl rand -hex 32")
		}
		c.Secret = []byte(s)
	}
	if known := append([]string{"shop"}, Parts...); !slices.Contains(known, c.Serve) {
		complain("MUSHOP_SERVE", "must be one of %s", strings.Join(known, ", "))
	}
	return c, errors.Join(wrong...)
}
