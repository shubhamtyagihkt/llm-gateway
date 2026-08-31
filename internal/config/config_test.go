package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, dir, name, contents string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func TestLoad_Valid(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "models.yaml", `
routes:
  - model: gpt-4o
    provider: openai
    upstream_model: gpt-4o
  - model: claude-fast
    provider: anthropic
    upstream_model: claude-sonnet-5
    fallback: [gpt-4o]

providers:
  openai:
    api_key_env: OPENAI_API_KEY
  anthropic:
    api_key_env: ANTHROPIC_API_KEY
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	route, ok := cfg.Route("claude-fast")
	if !ok {
		t.Fatalf("Route(%q) not found", "claude-fast")
	}
	if route.Provider != "anthropic" || route.UpstreamModel != "claude-sonnet-5" {
		t.Errorf("Route(%q) = %+v, unexpected fields", "claude-fast", route)
	}

	if _, ok := cfg.Route("does-not-exist"); ok {
		t.Errorf("Route() found a route that shouldn't exist")
	}
}

func TestLoad_UndefinedProvider(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "models.yaml", `
routes:
  - model: gpt-4o
    provider: openai
    upstream_model: gpt-4o
providers: {}
`)

	if _, err := Load(path); err == nil {
		t.Fatal("Load() error = nil, want error for undefined provider")
	}
}

func TestLoad_DuplicateRoute(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "models.yaml", `
routes:
  - model: gpt-4o
    provider: openai
    upstream_model: gpt-4o
  - model: gpt-4o
    provider: openai
    upstream_model: gpt-4o-2
providers:
  openai:
    api_key_env: OPENAI_API_KEY
`)

	if _, err := Load(path); err == nil {
		t.Fatal("Load() error = nil, want error for duplicate route")
	}
}

func TestLoad_UnknownFallback(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "models.yaml", `
routes:
  - model: gpt-4o
    provider: openai
    upstream_model: gpt-4o
    fallback: [does-not-exist]
providers:
  openai:
    api_key_env: OPENAI_API_KEY
`)

	if _, err := Load(path); err == nil {
		t.Fatal("Load() error = nil, want error for unknown fallback")
	}
}

func TestLoadPricing_MissingFileIsEmpty(t *testing.T) {
	dir := t.TempDir()
	table, err := LoadPricing(filepath.Join(dir, "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("LoadPricing() error = %v", err)
	}
	if price := table.Price("openai", "gpt-4o"); price != (ModelPrice{}) {
		t.Errorf("Price() = %+v, want zero value", price)
	}
}

func TestLoadPricing_Valid(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "pricing.yaml", `
openai:
  gpt-4o: { input: 2.50, output: 10.00 }
`)

	table, err := LoadPricing(path)
	if err != nil {
		t.Fatalf("LoadPricing() error = %v", err)
	}
	want := ModelPrice{Input: 2.50, Output: 10.00}
	if got := table.Price("openai", "gpt-4o"); got != want {
		t.Errorf("Price() = %+v, want %+v", got, want)
	}
}
