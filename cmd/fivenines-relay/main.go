// Command fivenines-relay is the internet relay for the Five Nines party game:
// rooms keyed by game code, forwarding messages between the phones in a room.
// The host phone runs the game; the relay knows no game rules.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/moensch/fivenines-relay/internal/relay"
)

var version = "dev" // set with -ldflags "-X main.version=..."

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fivenines-relay:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := relay.DefaultConfig
	addr := flag.String("addr", env("RELAY_ADDR", ":8080"), "listen address (env RELAY_ADDR)")
	flag.DurationVar(&cfg.HostGrace, "host-grace", envDuration("RELAY_HOST_GRACE", cfg.HostGrace),
		"how long a room stays open after the host drops (env RELAY_HOST_GRACE)")
	flag.IntVar(&cfg.MaxPlayers, "max-players", envInt("RELAY_MAX_PLAYERS", cfg.MaxPlayers), "players per room, host included (env RELAY_MAX_PLAYERS)")
	flag.IntVar(&cfg.MaxRooms, "max-rooms", envInt("RELAY_MAX_ROOMS", cfg.MaxRooms), "rooms on this relay (env RELAY_MAX_ROOMS)")
	debug := flag.Bool("debug", os.Getenv("RELAY_DEBUG") != "", "debug logging (env RELAY_DEBUG)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return nil
	}

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	// The secret only comes from the environment, so it never shows up in `ps`.
	secret := os.Getenv("RELAY_SECRET")
	if secret == "" {
		log.Warn("RELAY_SECRET is not set: anyone can use this relay (fine for local development)")
	}

	hub := relay.NewHub(cfg, log)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           relay.NewServer(hub, secret, log),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", *addr, "version", version, "hostGrace", cfg.HostGrace.String(),
		"maxPlayers", cfg.MaxPlayers, "maxRooms", cfg.MaxRooms, "auth", secret != "")

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	hub.Close() // tell every room, so phones don't wait for a timeout
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx) // hijacked WebSockets aren't tracked; hub.Close already ended them
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil {
		return v
	}
	return def
}
