package identity

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	clusterAPI        = "https://kubernetes.default.svc"
	serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"
)

type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

func (k jwk) rsaKey() (*rsa.PublicKey, error) {
	n, errN := base64.RawURLEncoding.DecodeString(k.N)
	e, errE := base64.RawURLEncoding.DecodeString(k.E)
	if k.Kty != "RSA" || errN != nil || errE != nil {
		return nil, fmt.Errorf("unsupported key %q", k.Kid)
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
}

// clusterKeys refetches when a token names an unseen key, at most once a minute.
type clusterKeys struct {
	fetch     func() (issuer string, keys []jwk, err error)
	mu        sync.Mutex
	issuer    string
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func newClusterKeys() *clusterKeys {
	return &clusterKeys{fetch: fetchClusterKeys}
}

func (c *clusterKeys) verify(parts []string) (string, error) {
	var header tokenHeader
	if !decodeSegment(parts[0], &header) || header.Alg != "RS256" {
		return "", ErrInvalidToken
	}
	key, issuer := c.lookup(header.Kid)
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if key == nil || err != nil {
		return "", ErrInvalidToken
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return "", ErrInvalidToken
	}
	return issuer, nil
}

func (c *clusterKeys) lookup(kid string) (*rsa.PublicKey, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if key, ok := c.keys[kid]; ok {
		return key, c.issuer
	}
	if time.Since(c.fetchedAt) < time.Minute {
		return nil, ""
	}
	c.fetchedAt = time.Now()
	issuer, fetched, err := c.fetch()
	if err != nil {
		slog.Default().Error("service_token_keys_fetch_failed", "error", err.Error())
		return nil, ""
	}
	c.issuer = issuer
	c.keys = map[string]*rsa.PublicKey{}
	for _, k := range fetched {
		key, err := k.rsaKey()
		if err != nil {
			slog.Default().Warn("service_token_key_skipped", "kid", k.Kid, "error", err.Error())
			continue
		}
		c.keys[k.Kid] = key
	}
	return c.keys[kid], c.issuer
}

func fetchClusterKeys() (string, []jwk, error) {
	client, token, err := clusterClient()
	if err != nil {
		return "", nil, err
	}
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	if err := getJSON(client, token, clusterAPI+"/.well-known/openid-configuration", &discovery); err != nil {
		return "", nil, err
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := getJSON(client, token, clusterAPI+"/openid/v1/jwks", &set); err != nil {
		return "", nil, err
	}
	return discovery.Issuer, set.Keys, nil
}

func clusterClient() (*http.Client, string, error) {
	token, err := os.ReadFile(filepath.Join(serviceAccountDir, "token"))
	if err != nil {
		return nil, "", fmt.Errorf("read service account token: %w", err)
	}
	ca, err := os.ReadFile(filepath.Join(serviceAccountDir, "ca.crt"))
	if err != nil {
		return nil, "", fmt.Errorf("read cluster CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, "", errors.New("cluster CA holds no PEM certificate")
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}
	return client, strings.TrimSpace(string(token)), nil
}

func getJSON(client *http.Client, token, url string, into any) error {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("build request %s: %w", url, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("get %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}
	return nil
}
