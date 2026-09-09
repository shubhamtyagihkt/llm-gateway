// Package auth resolves an API key to a tenant identity. Keys are stored
// hashed at rest (docs/DESIGN.md ​§13); a concrete Authenticator (flat file
// or Redis-backed for v1.0) is added alongside the HTTP layer.
package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrInvalidKey is returned for an unknown, revoked, or malformed API key.
var ErrInvalidKey = errors.New("auth: invalid api key")

// Identity is the tenant an API key resolves to.
type Identity struct {
	TenantID      string
	RateLimitTier string
	AllowedModels []string
}

// Authenticator maps an API key to an Identity.
type Authenticator interface {
	Authenticate(ctx context.Context, apiKey string) (Identity, error)
}

// StaticAuthenticator is an in-memory authenticator intended for a single
// gateway process. Keys are supplied by the process environment, not stored in
// configuration files.
type StaticAuthenticator struct {
	mu   sync.RWMutex
	keys map[string]Identity
}

// NewStatic builds an authenticator from key -> identity mappings.
func NewStatic(keys map[string]Identity) *StaticAuthenticator {
	copy := make(map[string]Identity, len(keys))
	for key, identity := range keys {
		copy[key] = identity
	}
	return &StaticAuthenticator{keys: copy}
}

// Authenticate uses constant-time comparisons to avoid leaking a matching
// prefix of a configured key.
func (a *StaticAuthenticator) Authenticate(_ context.Context, apiKey string) (Identity, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	for configured, identity := range a.keys {
		if len(apiKey) == len(configured) && subtle.ConstantTimeCompare([]byte(apiKey), []byte(configured)) == 1 {
			return identity, nil
		}
	}
	return Identity{}, ErrInvalidKey
}

// ParseKeys parses GATEWAY_API_KEYS. Each comma-separated entry has the form
// tenant_id:api_key[:model1|model2]. An omitted model list allows all routes.
func ParseKeys(value string) (map[string]Identity, error) {
	keys := make(map[string]Identity)
	if strings.TrimSpace(value) == "" {
		return keys, nil
	}
	for _, entry := range strings.Split(value, ",") {
		parts := strings.Split(strings.TrimSpace(entry), ":")
		if len(parts) < 2 || len(parts) > 3 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("auth: invalid API-key entry %q", entry)
		}
		identity := Identity{TenantID: parts[0], RateLimitTier: "default"}
		if len(parts) == 3 && parts[2] != "" {
			identity.AllowedModels = strings.Split(parts[2], "|")
		}
		if _, exists := keys[parts[1]]; exists {
			return nil, fmt.Errorf("auth: duplicate API key")
		}
		keys[parts[1]] = identity
	}
	return keys, nil
}

// Allows reports whether identity may access model. An empty allow-list means
// all configured models are allowed.
func Allows(identity Identity, model string) bool {
	if len(identity.AllowedModels) == 0 {
		return true
	}
	for _, allowed := range identity.AllowedModels {
		if model == allowed {
			return true
		}
	}
	return false
}
