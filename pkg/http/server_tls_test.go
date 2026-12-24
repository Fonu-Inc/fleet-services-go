package httpx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunServesTLSAndClosesThePlainPort(t *testing.T) {
	for _, tc := range []struct {
		name      string
		plainHTTP string
		plainOpen bool
	}{{"during the move", "true", true}, {"after the move", "", false}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, roots := testCertificate(t)
			plain, secure := freePort(t), freePort(t)
			t.Setenv("TLS_DIR", dir)
			t.Setenv("TLS_PORT", secure)
			t.Setenv("PLAIN_HTTP", tc.plainHTTP)

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
			go func() { done <- Run(ctx, ":"+plain, ok, slog.New(slog.DiscardHandler)) }()

			client := &http.Client{Transport: &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.com"}}}
			resp := getUntilUp(t, client, "https://127.0.0.1:"+secure)
			if resp.StatusCode != http.StatusNoContent || resp.ProtoMajor != 1 {
				t.Fatalf("got status %d over HTTP/%d", resp.StatusCode, resp.ProtoMajor)
			}
			conn, err := net.DialTimeout("tcp", "127.0.0.1:"+plain, time.Second)
			if err == nil {
				_ = conn.Close()
			}
			if (err == nil) != tc.plainOpen {
				t.Fatalf("plain port open = %v, want %v", err == nil, tc.plainOpen)
			}
			if _, err := http.Get("https://127.0.0.1:" + secure); err == nil {
				t.Fatal("a caller that does not trust the authority must be refused")
			}
			cancel()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func testCertificate(t *testing.T) (string, *x509.CertPool) {
	t.Helper()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	pair := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, block := range map[string]*pem.Block{
		"tls.crt": {Type: "CERTIFICATE", Bytes: pair.Certificate[0]},
		"tls.key": {Type: "PRIVATE KEY", Bytes: key},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return dir, roots
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

func getUntilUp(t *testing.T, client *http.Client, url string) *http.Response {
	t.Helper()
	var err error
	for range 50 {
		var resp *http.Response
		if resp, err = client.Get(url); err == nil {
			_ = resp.Body.Close()
			return resp
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(err)
	return nil
}
