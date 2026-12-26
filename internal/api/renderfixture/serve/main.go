//go:build render

// Command serve runs the fixture fanind for the render check: go run -tags render ./internal/api/renderfixture/serve.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/polandy/fanin/internal/api/renderfixture"
	"github.com/polandy/fanin/internal/safego"
)

const shutdownGrace = 5 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fixture fanind:", err)
		os.Exit(1)
	}
}

// load reads the fixture file at path, or the generated fixture when generate is set.
func load(path string, generate bool) (*renderfixture.Fixture, error) {
	if generate {
		raw, err := renderfixture.GenerateJSON(renderfixture.GeneratedSeed)
		if err != nil {
			return nil, err
		}
		fx, err := renderfixture.Load(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("load the generated fixture: %w", err)
		}
		return fx, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open fixture: %w; run from the repo root or pass -fixture", err)
	}
	fx, err := renderfixture.Load(file)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", path, err)
	}
	return fx, nil
}

func run() (err error) {
	addr := flag.String("addr", "127.0.0.1:7421", "listen address; must be a loopback address")
	path := flag.String("fixture", "internal/api/testdata/render/fixture.json", "fixture file")
	generate := flag.Bool("generate", false, "serve the generated hundreds fixture (seed renderfixture.GeneratedSeed) instead of -fixture")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("-addr %q: %w; pass host:port, e.g. 127.0.0.1:7421", *addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("-addr %q is not a loopback IP; the fixture serves 127.0.0.1 only", *addr)
	}
	fx, err := load(*path, *generate)
	if err != nil {
		return err
	}
	// Taken before the directories exist, so a signal at any later point still reaches Close.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	defer func() { err = errors.Join(err, fx.Close()) }()
	h, err := fx.Handler(renderfixture.Token)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w; pick a free port with -addr", *addr, err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: shutdownGrace}
	logger := slog.Default()
	safego.Go(ctx, logger, func(ctx context.Context) {
		<-ctx.Done()
		down, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(down); err != nil {
			logger.ErrorContext(ctx, "fixture fanind: shutdown", "err", err)
		}
	})
	fmt.Printf("listening on http://%s/ui/ token=%s\n", ln.Addr(), renderfixture.Token)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
