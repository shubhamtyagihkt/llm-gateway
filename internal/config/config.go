// Package config loads the gateway's routing table and pricing table
// (docs/DESIGN.md ​§7) from YAML files. This is the file most adopters edit
// to point the gateway at their own providers and models.
package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Route maps a client-facing model name to an upstream provider and model.
type Route struct {
	Model         string   `yaml:"model"`
	Provider      string   `yaml:"provider"`
	UpstreamModel string   `yaml:"upstream_model"`
	Endpoint      string   `yaml:"endpoint,omitempty"`
	Fallback      []string `yaml:"fallback,omitempty"`
}

// ProviderConfig holds the connection details for one provider.
type ProviderConfig struct {
	APIKeyEnv string `yaml:"api_key_env,omitempty"`
	BaseURL   string `yaml:"base_url,omitempty"`
}

// Config is the full routing configuration (models.yaml).
type Config struct {
	Routes    []Route                   `yaml:"routes"`
	Providers map[string]ProviderConfig `yaml:"providers"`
}

// ModelPrice is USD per 1M tokens for one model.
type ModelPrice struct {
	Input  float64 `yaml:"input"`
	Output float64 `yaml:"output"`
}

// PricingTable is provider -> upstream model -> price (pricing.yaml).
type PricingTable map[string]map[string]ModelPrice

// Load reads and validates the routing config at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}

	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}

	return &cfg, nil
}

func (c *Config) validate() error {
	seen := make(map[string]bool, len(c.Routes))
	for _, r := range c.Routes {
		if r.Model == "" {
			return fmt.Errorf("route missing model name")
		}
		if seen[r.Model] {
			return fmt.Errorf("duplicate route for model %q", r.Model)
		}
		seen[r.Model] = true

		if r.Provider == "" {
			return fmt.Errorf("route %q missing provider", r.Model)
		}
		if _, ok := c.Providers[r.Provider]; !ok {
			return fmt.Errorf("route %q references undefined provider %q", r.Model, r.Provider)
		}
		if r.UpstreamModel == "" {
			return fmt.Errorf("route %q missing upstream_model", r.Model)
		}
		for _, fb := range r.Fallback {
			if !routeExists(c.Routes, fb) {
				return fmt.Errorf("route %q has fallback %q with no matching route", r.Model, fb)
			}
		}
	}
	return nil
}

func routeExists(routes []Route, model string) bool {
	for _, r := range routes {
		if r.Model == model {
			return true
		}
	}
	return false
}

// Route looks up the route configured for a client-facing model name.
func (c *Config) Route(model string) (Route, bool) {
	for _, r := range c.Routes {
		if r.Model == model {
			return r, true
		}
	}
	return Route{}, false
}

// LoadPricing reads the pricing table at path. A missing file is not an
// error: an empty table means cost is computed as zero, which is correct
// for a self-hosted model with no metered price.
func LoadPricing(path string) (PricingTable, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return PricingTable{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}

	var table PricingTable
	if err := yaml.Unmarshal(data, &table); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return table, nil
}

// Price looks up the price for a provider/model, returning the zero value
// (treated as free) if none is configured.
func (t PricingTable) Price(provider, model string) ModelPrice {
	return t[provider][model]
}
