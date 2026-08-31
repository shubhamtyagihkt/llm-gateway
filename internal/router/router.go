// Package router resolves a client-facing model name to a route, per the
// loaded config. It is a pure function of config: no I/O, no provider
// knowledge (docs/DESIGN.md ​§5).
package router

import (
	"fmt"

	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
)

// ErrNoRoute is returned when a model has no configured route.
type ErrNoRoute struct {
	Model string
}

func (e *ErrNoRoute) Error() string {
	return fmt.Sprintf("router: no route configured for model %q", e.Model)
}

// Router resolves model names to routes using the loaded config.
type Router struct {
	cfg *config.Config
}

// New builds a Router from an already-validated config.
func New(cfg *config.Config) *Router {
	return &Router{cfg: cfg}
}

// Resolve returns the route configured for model, or ErrNoRoute if none
// exists.
func (r *Router) Resolve(model string) (config.Route, error) {
	route, ok := r.cfg.Route(model)
	if !ok {
		return config.Route{}, &ErrNoRoute{Model: model}
	}
	return route, nil
}

// FallbackChain returns the ordered chain of routes to try after the
// primary route fails: the primary itself, followed by each configured
// fallback route in order.
func (r *Router) FallbackChain(model string) ([]config.Route, error) {
	primary, err := r.Resolve(model)
	if err != nil {
		return nil, err
	}

	chain := make([]config.Route, 0, 1+len(primary.Fallback))
	chain = append(chain, primary)
	for _, fb := range primary.Fallback {
		route, err := r.Resolve(fb)
		if err != nil {
			return nil, fmt.Errorf("router: fallback chain for %q: %w", model, err)
		}
		chain = append(chain, route)
	}
	return chain, nil
}
