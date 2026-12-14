package config

import (
	"net"
	"net/url"
	"strings"

	"github.com/truckmoov/services-go/pkg/identity"
)

func (c Config) PostgresDSN() string {
	return postgresDSN(c.PostgresHost, c.PostgresPort, c.PostgresUser, c.PostgresPassword, c.PostgresDB, c.PostgresSSLMode)
}

func (c Config) TimescaleDSN() string {
	return postgresDSN(c.TimescaleHost, c.TimescalePort, c.TimescaleUser, c.TimescalePassword, c.TimescaleDB, c.TimescaleSSLMode)
}

func postgresDSN(host, port, user, password, dbName, sslMode string) string {
	dsn := url.URL{
		Scheme:   "postgres",
		Host:     net.JoinHostPort(strings.TrimSpace(host), strings.TrimSpace(port)),
		Path:     "/" + strings.TrimSpace(dbName),
		RawQuery: url.Values{"sslmode": {strings.TrimSpace(sslMode)}}.Encode(),
		User:     url.UserPassword(strings.TrimSpace(user), password),
	}
	if strings.TrimSpace(password) == "" {
		dsn.User = url.User(strings.TrimSpace(user))
	}
	return dsn.String()
}

// ServiceIdentity is the audience this service's incoming tokens carry and the
// account its outgoing ones name.
func (c Config) ServiceIdentity() string {
	return strings.ToLower(c.ServiceName)
}

func (c Config) UserTokenVerifier() (*identity.UserTokenVerifier, error) {
	return identity.NewUserTokenVerifier(c.UserTokenPublicKeys, c.legacySecret())
}

func (c Config) ServiceCaller() *identity.Caller {
	tokens := identity.NewServiceTokens(c.ServiceIdentity(), c.ServiceTokenDir, c.ServiceAuthDevSecret)
	return identity.NewCaller(c.ServiceIdentity(), tokens, c.legacySecret())
}

func (c Config) ServiceTokenVerifier() *identity.ServiceTokenVerifier {
	return identity.NewServiceTokenVerifier(c.ServiceIdentity(), c.ServiceAuthDevSecret)
}

func (c Config) legacySecret() string {
	if c.LegacyTokensAccepted {
		return c.JWTSecret
	}
	return ""
}
