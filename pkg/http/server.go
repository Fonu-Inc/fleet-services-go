package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 15 * time.Second
	defaultWriteTimeout      = 30 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultMaxHeaderBytes    = 1 << 20
	defaultMaxBodyBytes      = 1 << 20
)

type originalBodyKey struct{}

func withMaxBodyBytes(next http.Handler, limit int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r = r.WithContext(context.WithValue(r.Context(), originalBodyKey{}, r.Body))
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

// LimitBody replaces the default body cap; a reader stacked on the default could only lower it.
func LimitBody(w http.ResponseWriter, r *http.Request, limit int64) {
	body := r.Body
	if original, ok := r.Context().Value(originalBodyKey{}).(io.ReadCloser); ok {
		body = original
	}
	if body != nil {
		r.Body = http.MaxBytesReader(w, body, limit)
	}
}

const defaultTLSPort = "8443"

// Run serves plain HTTP on addr. With TLS_DIR set it serves HTTPS with that certificate on
// TLS_PORT instead, and keeps the plain address open only while PLAIN_HTTP is true.
func Run(ctx context.Context, addr string, handler http.Handler, log *slog.Logger) error {
	dir := os.Getenv("TLS_DIR")
	if dir == "" {
		return serveOn(ctx, addr, "", handler, log)
	}
	port := os.Getenv("TLS_PORT")
	if port == "" {
		port = defaultTLSPort
	}
	// shortcut: only for the move to TLS, while some callers still use the plain port; delete afterwards.
	if os.Getenv("PLAIN_HTTP") == "true" {
		go func() {
			if err := serveOn(ctx, addr, "", handler, log); err != nil {
				log.Error("plain_http_server_failed", "error", err.Error())
			}
		}()
	}
	return serveOn(ctx, ":"+port, dir, handler, log)
}

func serveOn(ctx context.Context, addr, tlsDir string, handler http.Handler, log *slog.Logger) error {
	server := &http.Server{
		Addr:              addr,
		Handler:           withMaxBodyBytes(handler, defaultMaxBodyBytes),
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      defaultWriteTimeout,
		IdleTimeout:       defaultIdleTimeout,
		MaxHeaderBytes:    defaultMaxHeaderBytes,
		Protocols:         new(http.Protocols),
	}
	// HTTP/2 would hold every request from a caller on one connection, so on one pod.
	server.Protocols.SetHTTP1(true)

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Warn("http_server_shutdown_incomplete", "error", err.Error())
		}
	}()

	log.Info("http_server_starting", "addr", addr, "tls", tlsDir != "")
	listen := server.ListenAndServe
	if tlsDir != "" {
		listen = func() error {
			return server.ListenAndServeTLS(filepath.Join(tlsDir, "tls.crt"), filepath.Join(tlsDir, "tls.key"))
		}
	}
	if err := listen(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve http on %s: %w", addr, err)
	}

	<-drained
	return nil
}
