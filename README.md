# LLM Gateway

A production-grade proxy that sits in front of any number of LLM providers —
OpenAI, Anthropic, or your own self-hosted model — and speaks one unified,
OpenAI-compatible API to every caller.

**Status:** pre-v1.0. A usable single-process OpenAI-compatible gateway is
implemented: gateway-key authentication, routing, OpenAI-compatible upstream
dispatch (including SSE), in-memory rate limiting/cache/circuit breaking,
accounting, and Prometheus instrumentation. Redis-backed, distributed state
and additional provider adapters remain future work.

## Why

Every company deploying AI ends up rebuilding the same layer in front of
whichever provider they picked: somewhere to hold API keys, enforce quotas,
retry transient failures, fail over on an outage, avoid paying for duplicate
work, and answer "how much did this cost us this month." Building it forces
the same skills across the board — concurrency, backpressure, caching,
streaming, observability — regardless of which model is behind it.

This project is that layer, built once and meant to be dropped into any
stack with configuration.

## Designed to be adopted, not forked

The gateway draws a hard line between what's shared and what varies per
deployment:

- **Shared** (the pipeline every company needs, and shouldn't have to
  rebuild): auth, per-key rate limiting, semantic caching, retries, circuit
  breaking, token/cost accounting, metrics.
- **Config, per deployment** (`models.yaml` + environment variables): which
  providers you use, which models map to which upstream, API keys, rate
  limit tiers, cache thresholds, pricing table.

Adopting the gateway for your own stack is normally a config change: point a
route at your provider, set the credential env var, tune the rate limit and
cache threshold, done. New code is only needed when onboarding a provider
that isn't already OpenAI-compatible — and even then it's a single small
adapter behind one interface (see [`docs/DESIGN.md` §5](docs/DESIGN.md)),
not a change to auth, caching, routing, or resilience. Any OpenAI-compatible
endpoint (vLLM, Ollama, most self-hosted serving stacks) works out of the box
with zero code.

## Features

- Multi-provider routing behind a single unified, OpenAI-compatible API
- SSE streaming pass-through
- API-key authentication
- Token-bucket rate limiting, per key
- Semantic response caching (embedding similarity, not just exact match)
- Retries with backoff, per-provider circuit breaker, and configurable
  fallback routing
- Token and cost accounting per request and per key
- Prometheus metrics

## Architecture

Single Go binary, stateless and horizontally scaled, with Redis as the only
external dependency (rate-limit buckets, semantic cache, shared circuit-breaker
state). Numbers below trace one request end to end on a cache miss; the
dashed cache-hit path returns after step 5, skipping resilience and the
provider call entirely.

```mermaid
flowchart TB
    Client["Client / SDK<br/>OpenAI-compatible request"]

    subgraph GW["Gateway process — stateless, horizontally scaled"]
        direction TB
        HTTP["① HTTP / SSE"]
        Auth["② Auth"]
        RL["③ Rate Limiter"]
        Router["④ Router"]
        Cache["⑤ Semantic Cache"]
        Resilience["⑥ Resilience<br/>retry + breaker"]
        Adapters["⑦ Adapters"]

        HTTP --> Auth --> RL --> Router --> Cache
        Cache -- miss --> Resilience --> Adapters
    end

    Redis[("Redis")]
    OpenAI[("OpenAI")]
    Anthropic[("Anthropic")]
    Local[("Local / self-hosted<br/>OpenAI-compatible")]

    Client -->|"① request"| HTTP
    Cache -. "cache hit" .-> HTTP
    Adapters -->|"⑧"| OpenAI
    Adapters -->|"⑧"| Anthropic
    Adapters -->|"⑧"| Local
    RL -.-> Redis
    Cache -.-> Redis
    Resilience -.-> Redis
```

## Configuring it for your own deployment

The one file most adopters touch is the routing table — everything else
(auth, caching, resilience, metrics) applies automatically to every route:

```yaml
# models.yaml
routes:
  - model: gpt-4o                # what your callers send as "model"
    provider: openai
    upstream_model: gpt-4o

  - model: internal-llama
    provider: local
    upstream_model: llama-3.1-70b
    endpoint: http://your-vllm-host:8000/v1   # OpenAI-compatible, no code change

providers:
  openai:
    api_key_env: OPENAI_API_KEY
```

That's the full shape of adopting the gateway for a new company or project:
add a route, point it at a provider, set a key if one's needed. The full
schema — pricing table, fallback chains, per-route cache thresholds — is in
[`docs/DESIGN.md` §7](docs/DESIGN.md).

## Development

Requires Go 1.25+.

```sh
cp .env.example .env         # fill in the keys for providers you'll use
export $(cat .env | xargs)
make run                     # builds and starts the gateway on :8081
make test                    # go test ./... -race -cover
make lint                    # golangci-lint run ./...
```

The server starts against the example config in `configs/`; edit
`configs/models.yaml` to point it at your own providers and models.

Set a gateway key before sending client traffic. `GATEWAY_API_KEYS` uses
comma-separated `tenant_id:api_key[:model1|model2]` entries; an omitted model
list grants the key access to every configured route. For example:

```sh
export GATEWAY_API_KEYS='development:local-gateway-key'
```

Then point an OpenAI-compatible client at `http://localhost:8081/v1` and send
`Authorization: Bearer local-gateway-key`. The development cache uses a
process-local token-hash similarity index and only caches completed,
non-streaming requests; streaming requests are forwarded as SSE.

## Documentation

- [`docs/DESIGN.md`](docs/DESIGN.md) — the high-level design: requirements,
  component interfaces, request lifecycle, config schema, resilience and
  caching strategy, observability, and the trade-offs behind each choice.

## Roadmap

Implementation proceeds in independently demoable milestones, from a
single-provider skeleton through auth, accounting, resilience, a second
provider, and semantic caching. See
[`docs/DESIGN.md` §16](docs/DESIGN.md) for the full build order.

## Contributing

Issues and PRs are welcome once the initial implementation lands. Until
then, the design doc is the best place to weigh in on architecture — open an
issue if something there looks wrong or missing.
