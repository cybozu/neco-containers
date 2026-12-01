package main

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// serve serves HTTP on the listener ln until ctx is canceled. Then it shuts down the server gracefully.
// It returns after all handlers have returned.
//
// http.Server.Shutdown does not wait for hijacked connections, e.g. WebSockets.
// httputil.ReverseProxy returns from the handler after it finishes relaying such a connection.
// So serve waits for the handlers by itself. To do so, it wraps server.Handler.
func serve(ctx context.Context, server *http.Server, ln net.Listener) error {
	var handlers sync.WaitGroup
	handler := server.Handler
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		handler.ServeHTTP(w, r)
	})

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		if err := server.Shutdown(context.Background()); err != nil {
			slog.Warn("unclean shutdown", "addr", server.Addr, "error", err)
		}
	}()

	err := server.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		// Serve returns as soon as Shutdown is called.
		// Wait for active requests, and then for the handlers of hijacked connections.
		// No handler starts after Shutdown returns. So handlers.Wait does not race with handlers.Add.
		<-shutdownDone
		handlers.Wait()
		return nil
	}
	return err
}

// loggingResponseWriter records the status code and response size for access logs.
type loggingResponseWriter struct {
	http.ResponseWriter
	status int
	size   int64
}

func newLoggingResponseWriter(w http.ResponseWriter) *loggingResponseWriter {
	return &loggingResponseWriter{ResponseWriter: w, status: http.StatusOK}
}

func (w *loggingResponseWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *loggingResponseWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.size += int64(n)
	return n, err
}

// Unwrap allows http.ResponseController to access Flush of the underlying writer.
func (w *loggingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// Hijack records the status as 101 when the connection is hijacked.
// httputil.ReverseProxy hijacks the connection only to switch protocols, e.g. to WebSocket.
// It writes the 101 response to the connection without calling WriteHeader.
// http.ResponseController uses this method before Unwrap.
func (w *loggingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, brw, err
}

func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startTime := time.Now()
		lw := newLoggingResponseWriter(w)
		defer func() {
			// httputil.ReverseProxy panics with http.ErrAbortHandler
			// if copying the response body fails after the headers are sent.
			// Log the request anyway, and re-panic so that net/http aborts the response.
			v := recover()
			switch {
			case v == nil:
			case r.Context().Err() != nil:
				lw.status = statusClientClosedRequest
			case v == http.ErrAbortHandler:
				lw.status = http.StatusBadGateway
			default:
				lw.status = http.StatusInternalServerError
			}
			writeAccessLog(r, lw, time.Since(startTime))
			if v != nil {
				panic(v)
			}
		}()
		next.ServeHTTP(lw, r)
	})
}

func writeAccessLog(r *http.Request, lw *loggingResponseWriter, responseTime time.Duration) {
	attrs := []slog.Attr{
		slog.Float64("response_time", responseTime.Seconds()),
		slog.String("protocol", r.Proto),
		slog.Int("http_status_code", lw.status),
		slog.String("http_method", r.Method),
		slog.String("url", r.RequestURI),
		slog.String("http_host", r.Host),
		slog.Int64("request_size", r.ContentLength),
		slog.Int64("response_size", lw.size),
	}
	if ip, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		attrs = append(attrs, slog.String("remote_ipaddr", ip))
	}
	if ua := r.Header.Get("User-Agent"); ua != "" {
		attrs = append(attrs, slog.String("http_user_agent", ua))
	}

	lv := slog.LevelInfo
	switch {
	case lw.status >= 500:
		lv = slog.LevelError
	case lw.status >= 400:
		lv = slog.LevelWarn
	}
	slog.LogAttrs(r.Context(), lv, "access", attrs...)
}
