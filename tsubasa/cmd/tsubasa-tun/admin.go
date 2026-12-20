// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/AFK-in-RL/tsubasa/relay"
)

// startAdminServer exposes local health and per-peer traffic statistics on
// either a Unix domain socket ("unix:///path/to.sock") or TCP address ("127.0.0.1:port").
func startAdminServer(addr string, tracker *relay.TrafficTracker) (func(), error) {
	var (
		ln       net.Listener
		err      error
		sockPath string
	)
	if p, ok := strings.CutPrefix(addr, "unix://"); ok {
		sockPath = strings.TrimSpace(p)
		if sockPath == "" {
			return nil, fmt.Errorf("admin-listen unix socket path is empty")
		}
		if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
			return nil, fmt.Errorf("admin-listen mkdir: %w", err)
		}
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err != nil {
			return nil, err
		}
		_ = os.Chmod(sockPath, 0o600)
	} else {
		ln, err = net.Listen("tcp", addr)
		if err != nil {
			return nil, err
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		reset := r.URL.Query().Get("reset") == "1" || strings.EqualFold(r.URL.Query().Get("reset"), "true")
		snap := tracker.Snapshot(reset)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("tsubasa-tun: admin server stopped: %v", err)
		}
	}()

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		if sockPath != "" {
			_ = os.Remove(sockPath)
		}
	}, nil
}
