// Mushop-api runs the shop behind the MuShop storefront.
//
// By itself it is a whole shop with sample data. Every part of the shop can be
// answered by a service instead. See README.md for the settings.
package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/junior/mushop-api/internal/config"
	"github.com/junior/mushop-api/internal/helper"
	"github.com/junior/mushop-api/internal/page"
	"github.com/junior/mushop-api/internal/sample"
	"github.com/junior/mushop-api/internal/service"
	"github.com/junior/mushop-api/internal/shop"
	"github.com/junior/mushop-api/internal/storefront"
	"github.com/junior/mushop-api/internal/trace"
	"github.com/junior/mushop-api/internal/ucp"
	"github.com/junior/mushop-api/internal/web"
)

// version is set when a release is built.
var version = "dev"

func main() {
	slog.SetDefault(slog.New(trace.Log{Handler: slog.NewJSONHandler(os.Stdout, nil)}))
	slog.SetLogLoggerLevel(slog.LevelDebug) // what Go itself logs can have a piece of an answer in it
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // a second signal ends the program at once
	if err := run(ctx, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "mushop-api:", err)
		os.Exit(1)
	}
}

// run serves the shop until ctx ends.
func run(ctx context.Context, env func(string) string) error {
	c, err := config.Read(env)
	if err != nil {
		return err
	}
	metrics := web.NewMetrics()
	handler, err := newHandler(c, metrics)
	if err != nil {
		return err
	}
	front, ops := newServer(handler), newServer(opsHandler(metrics))
	frontListener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return fmt.Errorf("MUSHOP_LISTEN: %w", err)
	}
	opsListener, err := net.Listen("tcp", c.OpsListen)
	if err != nil {
		return fmt.Errorf("MUSHOP_OPS_LISTEN: %w", err)
	}
	log := slog.With("serves", c.Serve, "version", version, "address", frontListener.Addr().String(), "health", opsListener.Addr().String())
	if c.Serve == "shop" { // a part has no pages and no helper
		public := "only localhost"
		if c.PublicURL != nil {
			public = c.PublicURL.String()
		}
		log = log.With("public", public, "helper", cmp.Or(chat(c), "none"))
	}
	log.Info("open")

	failed := make(chan error, 2)
	go func() { failed <- front.Serve(frontListener) }()
	go func() { failed <- ops.Serve(opsListener) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	slog.Info("closing")
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
	defer cancel()
	if front.Shutdown(end) != nil {
		slog.Warn("closed, although somebody still waited for an answer")
	}
	return ops.Close()
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second, // the helper takes more for itself
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    32 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
	}
}

// newHandler puts the program together: the parts of the shop behind, the doors
// in front.
func newHandler(c config.Config, metrics *web.Metrics) (http.Handler, error) {
	s := sample.New()
	if c.Products != "" {
		folder, err := os.OpenRoot(c.Products)
		if err != nil {
			return nil, fmt.Errorf("MUSHOP_PRODUCTS: %w", err)
		}
		if s.Catalogue, err = sample.OpenCatalogue(folder.FS()); err != nil {
			return nil, fmt.Errorf("MUSHOP_PRODUCTS: %w", err)
		}
	}
	all := http.NewServeMux()
	if c.Serve != "shop" {
		web.Mount(all, "/", service.Routes(c.Serve, s))
		return web.Observed(metrics, web.SameSite(nil, all)), nil
	}
	service.Use(s, c.Services, metrics)

	// A person has a browser and a cookie.
	address, people := web.Address{Set: c.PublicURL}, http.NewServeMux()
	visitors := web.NewVisitors(secret(c), c.PublicURL != nil && c.PublicURL.Scheme == "https")
	door := &storefront.Door{Shop: s, Visitors: visitors, Address: address, Guest: guest(c), Chat: chat(c)}
	pages := &page.Pages{
		Shop: s, Visitors: visitors, Address: address, Guest: guest(c),
		Services: slices.Collect(maps.Keys(c.Services)), Storefront: c.Storefront != nil, Chat: chat(c),
	}
	web.Mount(people, "/api/", slices.Concat(door.Routes(), pages.Routes()))
	all.Handle("/api/", web.Own(web.SameSite(c.PublicURL, people)))

	// An agent has neither, and it gets a shop without a way to order.
	agents, answers := http.NewServeMux(), []web.Route{}
	switch chat(c) {
	case "rules":
		answers = []web.Route{{Pattern: "POST /api/helper", Handler: helper.Scripted(s, address)}}
	case "agent":
		answers = []web.Route{{Pattern: "POST /api/helper", Handler: helper.Agent(c.Helper, c.HelperRuns)}}
	}
	web.Mount(agents, "/api/ucp/", ucp.New(s, address, c.Storefront != nil, version, metrics).Routes())
	web.Mount(agents, "/api/helper", answers)
	for _, path := range []string{"/.well-known/ucp", "/api/ucp/", "/api/helper"} {
		all.Handle(path, web.Own(address.KnownOrigin(agents)))
	}

	if c.Storefront != nil {
		all.Handle("/", web.Storefront(c.Storefront))
	} else {
		all.Handle("GET /{$}", http.RedirectHandler("/api/", http.StatusSeeOther))
	}
	return web.Observed(metrics, all), nil
}

// secret returns what signs the cookies.
func secret(c config.Config) []byte {
	if c.Secret != nil {
		return c.Secret
	}
	for _, part := range []string{"cart", "customer", "order"} {
		if c.Services[part] != nil {
			slog.Warn("MUSHOP_SECRET is not set: after a restart, people do not find their cart and their orders again", "service", part)
			break
		}
	}
	return []byte(rand.Text())
}

// guest returns the sample customer, if the sample data has the customers.
func guest(c config.Config) *shop.Login {
	if c.Services["customer"] != nil {
		return nil
	}
	return &sample.Guest
}

// chat says who answers as the helper: rules, an agent, or nobody.
func chat(c config.Config) string {
	switch {
	case c.NoHelper, c.Helper != nil && c.HelperRuns == 0:
		return ""
	case c.Helper != nil:
		return "agent"
	}
	return "rules"
}

// opsHandler is for whoever runs the shop. It never asks the services: if one
// of them is away, a restart of the shop does not help.
func opsHandler(metrics *web.Metrics) http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") }
	mux.HandleFunc("GET /healthz", ok)
	mux.HandleFunc("GET /readyz", ok)
	mux.Handle("GET /metrics", metrics)
	return mux
}
