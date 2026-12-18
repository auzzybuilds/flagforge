// Command flagforge runs the FlagForge feature-flag service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/auzzybuilds/flagforge/internal/server"
	"github.com/auzzybuilds/flagforge/internal/store"
)

const version = "1.0.0"

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func main() {
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "version", "--version", "-version":
			fmt.Println("flagforge", version)
			return
		case "serve":
			args = args[1:]
		}
	}

	fs := flag.NewFlagSet("flagforge", flag.ExitOnError)
	addr := fs.String("addr", envOr("FLAGFORGE_ADDR", ":8080"), "address to listen on")
	dataPath := fs.String("data", envOr("FLAGFORGE_DATA", "./data.json"), "path to the JSON data file")
	secureCookies := fs.Bool("secure-cookies", envBool("FLAGFORGE_SECURE_COOKIES"), "mark session cookies Secure (use behind HTTPS)")
	sessionTTL := fs.Duration("session-ttl", 12*time.Hour, "session lifetime")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: flagforge [serve] [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}

	st, err := store.Open(*dataPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "flagforge: open store:", err)
		os.Exit(1)
	}
	srv := server.New(st, server.Config{
		Addr:          *addr,
		DataPath:      *dataPath,
		SecureCookies: *secureCookies,
		SessionTTL:    *sessionTTL,
	})

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("flagforge %s listening on %s (data: %s)\n", version, *addr, *dataPath)
		errCh <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, "flagforge: serve:", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
		fmt.Println("flagforge stopped")
	}
}
