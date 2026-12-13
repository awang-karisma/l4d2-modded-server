package panel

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

// Run starts the panel and blocks until shutdown.
func Run() (result error) {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	auth, generatedPassword, err := loadPanelAuth(os.Getenv, newAuthHTTPClient())
	if err != nil {
		return fmt.Errorf("configure panel authentication: %w", err)
	}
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
	game := newSupervisor(launch, stats)
	p := &panel{
		game: game, stats: stats,
		gameDir: launch.gameDir,
		modsDir: launch.modsDir, operation: make(chan struct{}, 1),
		ctx: ctx,
	}
	complete, err := gameSetupComplete(ctx, stats.db)
	if err != nil {
		return fmt.Errorf("check game setup: %w", err)
	}
	if complete && ctx.Err() == nil && !strings.EqualFold(env("PANEL_GAME_AUTOSTART", "true"), "false") {
		if err := p.start(); err != nil {
			log.Print(err)
		}
	}
	p.startWorkshopWorker()
	go game.pollQuery(ctx, launch.rconTarget())
	httpServer := &http.Server{
		Handler:           p.handler(auth),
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
	if generatedPassword != "" {
		log.Printf("L4D2 dashboard generated Basic Auth password for admin: %s", generatedPassword)
	}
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
