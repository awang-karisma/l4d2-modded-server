package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (result error) {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	launch, err := readLaunchConfig()
	if err != nil {
		return fmt.Errorf("resolve game launch paths: %w", err)
	}
	listener, err := net.Listen("tcp", env("PANEL_ADDR", ":8080"))
	if err != nil {
		return fmt.Errorf("listen for dashboard: %w", err)
	}
	defer listener.Close()
	stats, err := openStats(env("STATS_DB_PATH", "/data/rankings.db"))
	if err != nil {
		return fmt.Errorf("open rankings database: %w", err)
	}
	defer func() { result = errors.Join(result, stats.close()) }()
	if err := initConfig(stats.db); err != nil {
		return fmt.Errorf("initialize desired configuration: %w", err)
	}
	game := &supervisor{launch: launch, stats: stats, state: "stopped"}
	p := &panel{
		game: game, stats: stats,
		gameDir: launch.gameDir,
		modsDir: launch.modsDir, operation: make(chan struct{}, 1),
		ctx: ctx,
	}
	if ctx.Err() == nil && !strings.EqualFold(env("PANEL_AUTOSTART", "true"), "false") {
		if err := p.start(); err != nil {
			log.Print(err)
		}
	}
	p.startWorkshopWorker()
	go game.pollQuery(ctx, queryTargets(launch.bindIP, launch.port))
	httpServer := &http.Server{
		Handler:           p.handler(os.Getenv("PANEL_PASSWORD")),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 4 * time.Second,
		ReadTimeout:       8 * time.Second,
		WriteTimeout:      18 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	serve := make(chan error, 1)
	go func() { serve <- httpServer.Serve(listener) }()
	log.Printf("L4D2 dashboard listening on %s", listener.Addr())
	select {
	case <-ctx.Done():
	case err := <-serve:
		if !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
		cancel()
	}
	shutdown, stop := context.WithTimeout(context.Background(), 2*time.Second)
	if err := httpServer.Shutdown(shutdown); err != nil {
		_ = httpServer.Close()
	}
	stop()
	p.workshop.wait()
	p.acquire(context.Background())
	defer p.release()
	return errors.Join(result, game.stop(false))
}
