// Command pricehawk watches product pages and tells, on Telegram, when a
// product is back in stock or its price drops. It serves the web page where
// products are added and followed, and where it is set up.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // Honors TZ in images without a time zone database.

	"golang.org/x/sync/errgroup"

	"github.com/rrvieira/pricehawk/internal/checker"
	"github.com/rrvieira/pricehawk/internal/config"
	"github.com/rrvieira/pricehawk/internal/server"
	"github.com/rrvieira/pricehawk/internal/shop"
	"github.com/rrvieira/pricehawk/internal/store"
	"github.com/rrvieira/pricehawk/internal/watchlist"
	"github.com/rrvieira/pricehawk/web"
)

const (
	listenAddress   = ":7879"
	requestTimeout  = 30 * time.Second
	shutdownTimeout = 10 * time.Second
)

// shopGap is the least time between two requests to the same shop.
var shopGap = shop.DefaultGap

func main() {
	healthcheck := flag.Bool("healthcheck", false, "check that the running pricehawk is healthy and exit")
	flag.Parse()
	if *healthcheck {
		os.Exit(probe())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := listenAndRun(ctx)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "pricehawk: %v\n", err)
		os.Exit(1)
	}
}

func listenAndRun(ctx context.Context) error {
	ln, err := net.Listen("tcp", listenAddress)
	if err != nil {
		return err
	}
	return run(ctx, os.Getenv, os.Stdout, ln, http.DefaultTransport, web.Assets())
}

// probe asks the pricehawk running on this host for its health and returns
// the process exit code. The image has no shell or curl, so the binary does
// its own container health check.
func probe() int {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://127.0.0.1" + listenAddress + "/api/health")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// run runs pricehawk until ctx is done. It reads its configuration with
// getenv, logs to stdout, serves on ln, which it closes, the web UI in
// assets, and sends every outgoing request through transport.
func run(ctx context.Context, getenv func(string) string, stdout io.Writer, ln net.Listener, transport http.RoundTripper, assets fs.FS) error {
	defer ln.Close()

	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewTextHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	logger.Info("pricehawk is booting")

	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer func() {
		if err := db.Close(); err != nil {
			logger.Error("closing database", "error", err)
		}
	}()

	reader := shop.NewReader(shop.NewFetcher(transport, shopGap))
	c := &checker.Checker{Store: db, Reader: reader, Logger: logger}
	l := &live{
		store:   db,
		checker: c,
		http:    &http.Client{Timeout: requestTimeout, Transport: transport},
		logger:  logger,
	}
	if err := l.load(ctx); err != nil {
		return err
	}

	handler, err := server.New(server.Services{
		Products: watchlist.New(db, reader, c),
		Checker:  c,
		Settings: l,
	}, assets, logger)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		logger.Info("listening", "address", ln.Addr())
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
	g.Go(func() error {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	})
	g.Go(func() error {
		return c.Run(ctx)
	})

	if err := g.Wait(); !errors.Is(err, context.Canceled) {
		return err
	}
	logger.Info("pricehawk stopped")
	return nil
}
