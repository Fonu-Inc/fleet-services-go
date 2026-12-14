package identity

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The token says which service is calling; the acting-for headers say on whose
// behalf, and the receiver decides what that caller may do there.
const (
	ServiceTokenHeader     = "X-Service-Token"
	ActingForTenantHeader  = "X-Acting-For-Tenant"
	ActingForUserHeader    = "X-Acting-For-User"
	serviceAccountPrefix   = "system:serviceaccount:"
	devServiceTokenIssuer  = "truckmoov-dev"
	devServiceTokenSeconds = 300
)

type ServiceCaller struct {
	Service string
}

// ServiceTokens reads the per-callee Kubernetes service account token the
// kubelet mounts, so a token stolen from one call cannot be replayed against
// another service. Outside the cluster a dev secret signs short-lived tokens.
type ServiceTokens struct {
	self      string
	dir       string
	devSecret []byte
	now       func() time.Time
}

func NewServiceTokens(self, dir, devSecret string) *ServiceTokens {
	return &ServiceTokens{self: self, dir: dir, devSecret: devSecretOutsideCluster(devSecret), now: time.Now}
}

// For returns "" when this process has no way to identify itself to callee.
func (s *ServiceTokens) For(callee string) string {
	if s == nil {
		return ""
	}
	path := filepath.Join(s.dir, callee, "token")
	raw, err := os.ReadFile(path)
	if err == nil {
		return strings.TrimSpace(string(raw))
	}
	if !errors.Is(err, fs.ErrNotExist) {
		slog.Default().Warn("service_token_unreadable", "path", path, "error", err.Error())
	}
	if len(s.devSecret) == 0 {
		return ""
	}
	return hmacToken(s.devSecret, map[string]any{
		"iss": devServiceTokenIssuer,
		"sub": serviceAccountPrefix + "dev:" + s.self,
		"aud": []string{callee},
		"exp": s.now().Add(devServiceTokenSeconds * time.Second).Unix(),
	})
}

type ServiceTokenVerifier struct {
	self string
	keys *clusterKeys
	// namespace is this pod's own: only service accounts from it are callers.
	namespace string
	devSecret []byte
	now       func() time.Time
}

// NewServiceTokenVerifier trusts the cluster's service account keys inside
// Kubernetes, and the dev secret only outside it.
func NewServiceTokenVerifier(self, devSecret string) *ServiceTokenVerifier {
	v := &ServiceTokenVerifier{self: self, devSecret: devSecretOutsideCluster(devSecret), now: time.Now}
	if inCluster() {
		v.keys = newClusterKeys()
		raw, err := os.ReadFile(filepath.Join(serviceAccountDir, "namespace"))
		if err != nil {
			slog.Default().Error("service_account_namespace_unreadable", "effect", "every service token is refused", "error", err.Error())
		}
		v.namespace = strings.TrimSpace(string(raw))
	}
	return v
}

type serviceTokenPayload struct {
	Issuer    string          `json:"iss"`
	Subject   string          `json:"sub"`
	Audience  json.RawMessage `json:"aud"`
	Expiry    int64           `json:"exp"`
	NotBefore int64           `json:"nbf"`
}

func (v *ServiceTokenVerifier) Verify(token string) (ServiceCaller, error) {
	if v == nil {
		return ServiceCaller{}, ErrInvalidToken
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	var payload serviceTokenPayload
	switch {
	case len(parts) == 3 && v.keys != nil:
		issuer, err := v.keys.verify(parts)
		if err != nil || v.namespace == "" || !decodeSegment(parts[1], &payload) || payload.Issuer != issuer {
			return ServiceCaller{}, ErrInvalidToken
		}
		return v.caller(payload, v.namespace)
	case len(parts) == 2 && len(v.devSecret) > 0:
		if !hmacValid(v.devSecret, parts[0], parts[1]) || !decodeSegment(parts[0], &payload) || payload.Issuer != devServiceTokenIssuer {
			return ServiceCaller{}, ErrInvalidToken
		}
		return v.caller(payload, "")
	default:
		return ServiceCaller{}, ErrInvalidToken
	}
}

// caller accepts any namespace when given "", which only the dev path passes.
func (v *ServiceTokenVerifier) caller(p serviceTokenPayload, namespace string) (ServiceCaller, error) {
	now := v.now().Unix()
	if p.Expiry <= now || p.NotBefore > now || !audienceIncludes(p.Audience, v.self) {
		return ServiceCaller{}, ErrInvalidToken
	}
	account, ok := strings.CutPrefix(p.Subject, serviceAccountPrefix)
	ns, name, found := strings.Cut(account, ":")
	if !ok || !found || name == "" || (namespace != "" && ns != namespace) {
		return ServiceCaller{}, ErrInvalidToken
	}
	return ServiceCaller{Service: name}, nil
}

func audienceIncludes(raw json.RawMessage, self string) bool {
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return slices.Contains(many, self)
	}
	var one string
	return json.Unmarshal(raw, &one) == nil && one == self
}

func inCluster() bool {
	return os.Getenv("KUBERNETES_SERVICE_HOST") != ""
}

// A dev secret is refused inside the cluster, so a leaked one cannot impersonate a service there.
func devSecretOutsideCluster(secret string) []byte {
	if inCluster() || strings.TrimSpace(secret) == "" {
		return nil
	}
	return []byte(strings.TrimSpace(secret))
}
