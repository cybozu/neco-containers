package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

var flagListen = flag.String("listen", ":8000", "Listen address and port")

func main() {
	flag.Parse()
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))

	if err := run(*flagListen); err != nil {
		slog.Error("testhttpd exited with error", "error", err)
		os.Exit(1)
	}
}

func run(addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		slog.Info("received request", "http_method", r.Method, "url", r.RequestURI, "http_host", r.Host, "remote_addr", r.RemoteAddr)
		q := r.URL.Query()
		if s := q.Get("sleep"); s != "" {
			d, err := time.ParseDuration(s)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, "Please specify valid time")
				return
			}
			time.Sleep(d)
			_, _ = io.WriteString(w, fmt.Sprintf("Hello after sleeping %s", s))
			return
		}
		_, _ = io.WriteString(w, "Hello")
	})
	s := &http.Server{
		Handler:     mux,
		ReadTimeout: 30 * time.Second,
	}

	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("start listening", "addr", l.Addr().String())

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.Serve(l)
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down", "cause", context.Cause(ctx))
	// Wait for in-flight requests to complete without a timeout.
	if err := s.Shutdown(context.Background()); err != nil {
		return err
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	slog.Info("shutdown completed")
	return nil
}
