// Package auth resolves an API key to a tenant identity. Keys are stored
// hashed at rest (docs/DESIGN.md ​§13); a concrete Authenticator (flat file
// or Redis-backed for v1.0) is added alongside the HTTP layer.
package auth

import (
	"context"
	"errors"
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
