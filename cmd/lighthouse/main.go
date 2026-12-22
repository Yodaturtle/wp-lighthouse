// Command lighthouse runs the central management service for WordPress sites.
//
// Copyright (C) 2026 Nassi
// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"lighthouse/internal/api"
	"lighthouse/internal/app"
	"lighthouse/internal/config"
	"lighthouse/internal/gateway"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// version is the version of this build; the plugins carry their own in their headers.
var version = "1.12.1"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "gateway" {
		if err := runGateway(); err != nil {
			fmt.Fprintln(os.Stderr, "Gateway failed:\n"+err.Error())
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Startup failed:\n"+err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))

	ring, err := keys.LoadOrCreate(cfg.KeyDir)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	application, err := app.New(cfg, st, ring, log, version)
	if err != nil {
		return err
	}
	application.Start()

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           api.New(application),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	// Open live streams end first, or Shutdown would wait for them.
	srv.RegisterOnShutdown(application.Events.Close)
	errCh := make(chan error, 1)
	go func() {
		log.Info("lighthouse started", "version", version, "listen", cfg.Listen, "insecure", cfg.AllowInsecure)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-sig:
	}
	log.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
	application.Shutdown(ctx)
	return nil
}

// healthcheck is used by the container health check; it avoids shipping curl in the image.
// runGateway runs this binary as a gateway: it relays signed requests of a Lighthouse
// instance to sites, see package gateway.
func runGateway() error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	token := strings.TrimSpace(os.Getenv("LIGHTHOUSE_GATEWAY_TOKEN"))
	if file := os.Getenv("LIGHTHOUSE_GATEWAY_TOKEN_FILE"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("LIGHTHOUSE_GATEWAY_TOKEN_FILE: %w", err)
		}
		token = strings.TrimSpace(string(raw))
	}
	if len(token) < 32 {
		return fmt.Errorf("LIGHTHOUSE_GATEWAY_TOKEN (or _FILE) must hold the token shown in Lighthouse, at least 32 characters")
	}
	listen := os.Getenv("LIGHTHOUSE_LISTEN")
	if listen == "" {
		listen = ":8080"
	}
	var allow []string
	for _, a := range strings.Split(os.Getenv("LIGHTHOUSE_GATEWAY_ALLOW"), ",") {
		if a = strings.TrimSpace(a); a != "" {
			allow = append(allow, a)
		}
	}
	if len(allow) == 0 {
		log.Warn("LIGHTHOUSE_GATEWAY_ALLOW is empty: the gateway relays nothing until it names the allowed hosts")
	}
	local := os.Getenv("LIGHTHOUSE_ALLOW_INSECURE") == "1"
	h := gateway.NewHandlerLocal(token, allow, version, log, local)
	if dir := strings.TrimSpace(os.Getenv("LIGHTHOUSE_GATEWAY_STORAGE")); dir != "" {
		// Files for Lighthouse stay inside this folder; names cannot leave it, links neither.
		root, err := os.OpenRoot(dir)
		if err != nil {
			return fmt.Errorf("LIGHTHOUSE_GATEWAY_STORAGE: %w", err)
		}
		defer root.Close()
		h.Store = root
		log.Info("gateway keeps files", "folder", dir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return gateway.Serve(ctx, listen, h)
}

func healthcheck() int {
	addr := os.Getenv("LIGHTHOUSE_LISTEN")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
