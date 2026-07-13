# LLM Gateway — High-Level Design

## 1. Problem statement

Every team shipping an LLM feature ends up rebuilding the same layer in front of
whichever provider they picked: a place to hold API keys, enforce quotas, retry
transient failures, fail over when a provider has an outage, avoid paying for
duplicate work, and answer "how much did this cost us this month." Teams that
skip it end up with API keys scattered across services, no shared rate limit,
and no visibility into spend until the invoice arrives.

This project is that layer: a single Go binary that sits between application
code and any number of LLM providers, speaking one API in and translating to
each provider's native API out.

### 1.1 Design principle: config over code

A secondary goal, on top of the feature list, is that this gateway should be
adoptable by another company with configuration changes, not a fork. That
constraint shapes the architecture in two concrete ways:

- Everything that legitimately varies per deployment — which providers are in
  use, model-name mappings, credentials, rate-limit tiers, cache thresholds,
  pricing — lives in `models.yaml` / environment variables (§7), not in code.
- Everything provider-specific is pushed behind the single `Provider`
  interface (§5). Auth, rate limiting, routing, caching, and resilience are
  all written against that interface and never against a concrete provider,
  so the only code an adopter writes is a new adapter for a provider that
  isn't already OpenAI-compatible — and even that is additive, not a change
  to any existing component.

This is why §17 treats "unified API vs. passthrough" and "in-process
resilience vs. mesh-level" as trade-offs decided partly on portability
grounds, not just technical merit.

## 2. Scope

**v1.0 feature set**
- Multi-provider routing (OpenAI, Anthropic, and any OpenAI-compatible
  self-hosted endpoint — vLLM, Ollama, etc.)
- Unified OpenAI-style request/response schema at the edge
- SSE streaming pass-through
- API-key authentication
- Token-bucket rate limiting, per key
- Semantic response caching (embedding similarity, not just exact match)
- Retries with backoff + per-provider circuit breaker + fallback routing
- Token and cost accounting per request/key
- Prometheus metrics

**Build order (see §16):** implementation starts with a single provider
(OpenAI) wired straight through the full pipeline — auth, rate limit, cache,
accounting, metrics — so every cross-cutting concern is proven before a
second provider adapter is added. Multi-provider routing and failover are
architected from day one (the `Provider` interface, config schema, and router
all assume N providers); only the adapter implementations are added
incrementally.

**Non-goals for v1.0**
- A UI / admin console (config is file-based)
- Fine-tuning, embeddings-as-a-product, or any endpoint beyond chat
  completions
- Multi-region active-active deployment (single-region, multi-replica is the
  target)
- Per-tenant billing/invoicing (cost *accounting* yes, billing integration no)

## 3. Requirements

### Functional
- Accept an OpenAI-compatible `POST /v1/chat/completions` request (streaming
  and non-streaming) and return an OpenAI-compatible response, regardless of
  which provider actually served it.
- Route by the `model` field to a configured provider + upstream model name.
- Reject unauthenticated or over-quota requests before any upstream call is
  made.
- Serve a semantically equivalent cached response when one exists above a
  configurable similarity threshold.
- Retry a bounded number of times on transient upstream failures, then fail
  over to a configured backup provider, then fail the request.
- Record token usage and computed cost for every request that reaches a
  provider.
- Expose Prometheus metrics and a health endpoint.

### Non-functional
- **Latency overhead**: gateway-added latency (everything except the actual
  provider round-trip) should stay in low single-digit milliseconds at p50
  and under ~10ms at p99 for the non-cache-hit path; cache hits should be
  well under that since there's no provider call at all.
- **Availability**: the gateway itself must not be a lower-availability link
  than the providers it fronts — replicas are stateless, so a single replica
  crash never loses in-flight requests on other replicas.
- **Horizontal scalability**: adding replicas must linearly increase
  throughput; the only shared state is Redis.
- **Backpressure**: under upstream saturation the gateway degrades by
  rejecting new work (429/503) rather than by unbounded queueing or memory
  growth.
- **Observability**: every request is attributable to a key, model, provider,
  cache outcome, and cost, without additional instrumentation in caller code.
- **Adoptability**: onboarding a new deployment (new company, new project) is
  a config change — new routes, keys, thresholds — not a code change. New
  code is only required to add a provider with no OpenAI-compatible surface,
  and is confined to a single adapter behind the `Provider` interface (§1.1, §5).

## 4. High-level architecture

```mermaid
flowchart TB
    Client["Client / SDK<br/>OpenAI-compatible request"]

    subgraph GW["Gateway process — stateless, horizontally scaled"]
        direction TB
        HTTP["① HTTP / SSE<br/>request in · stream out"]
        Auth["② Auth<br/>key → identity"]
        RL["③ Rate Limiter<br/>token bucket / key"]
        Router["④ Router<br/>model → provider"]
        Cache["⑤ Semantic Cache<br/>embed + kNN lookup"]
        Resilience["⑥ Resilience<br/>retry + circuit breaker"]
        Adapters["⑦ Adapters<br/>schema translate"]

        Config["Config Loader<br/>models.yaml · keys · pricing"]
        Acct["Accounting<br/>tokens → cost (async)"]
        Metrics["Metrics<br/>/metrics"]

        HTTP --> Auth --> RL --> Router --> Cache
        Cache -- miss --> Resilience --> Adapters
    end

    Redis[("Redis<br/>rate-limit buckets · cache vectors+responses · breaker state")]
    Embed["Embedding Backend<br/>local model or provider API"]
    Prom["Prometheus"]

    OpenAI[("OpenAI")]
    Anthropic[("Anthropic")]
    Local[("Local / self-hosted<br/>OpenAI-compatible")]

    Client -->|"① request"| HTTP
    Cache -. "cache hit: return, skip ⑥⑦⑧" .-> HTTP
    Adapters -->|"⑧ dispatch"| OpenAI
    Adapters -->|"⑧ dispatch"| Anthropic
    Adapters -->|"⑧ dispatch"| Local

    RL -.-> Redis
    Cache -.-> Redis
    Resilience -.-> Redis
    Cache -.-> Embed
    Metrics -.-> Prom
    Config -.-> Auth
    Config -.-> Router
    Cache -.-> Acct
    Resilience -.-> Acct
```

A live, higher-fidelity version of this diagram (with a legend for line
styles and circuit-breaker states) is linked from the README.

**Narrative walk-through, cache miss:**

1. Client sends `POST /v1/chat/completions` with `Authorization: Bearer <gateway-key>`.
2. **HTTP/SSE layer** parses the request, assigns a request ID, and opens (if
   requested) an SSE response stream.
3. **Auth** resolves the key to a tenant identity. Unknown/revoked keys are
   rejected with 401 before any further work happens.
4. **Rate limiter** checks a Redis-backed token bucket for that key. Over
   quota → 429 with `Retry-After`, again before any provider work.
5. **Router** reads the request's `model` field and looks up the configured
   provider + upstream model name + fallback chain from the routing table.
6. **Semantic cache** embeds the prompt and does a similarity search against
   previously cached (embedding, response) pairs scoped to that route. On a
   miss, it continues to step 7 (on a hit, see below).
7. **Resilience layer** checks the circuit breaker state for the target
   provider. If closed or half-open, it proceeds; if open, it either fails
   fast or routes to the fallback provider per config.
8. **Adapter** translates the unified request into the provider's native
   schema and makes the call, with retry/backoff on retryable errors
   (timeouts, 429, 5xx).
9. The response — streamed or buffered — is relayed back through the
   HTTP/SSE layer to the client. Once complete, **accounting** records token
   usage and cost, and the **cache** stores the (embedding, response) pair.
   Both are off the client's critical path.
10. **Metrics** are emitted at every stage throughout (latency, outcome,
    cache hit/miss, retry count, breaker state, tokens, cost).

**Cache hit** short-circuits at step 6: the cached response is returned (reconstructed as an
SSE stream if the client asked for streaming) and steps 7–9 never run — no
provider call, no retry logic, no circuit breaker check.

## 5. Component deep-dive

| Component | Responsibility | Notes |
|---|---|---|
| **HTTP/SSE server** | Parse requests, manage streaming responses, request-scoped context/cancellation | `net/http` + `context`; client disconnect cancels the whole downstream chain including the in-flight provider call |
| **Auth** | Map API key → tenant identity | Keys stored hashed (never plaintext at rest); identity attached to `context.Context` for downstream layers |
| **Rate Limiter** | Enforce per-key request/token quotas | Token bucket, atomic Redis Lua script so concurrent replicas don't double-spend a bucket |
| **Router** | `model` string → `{provider, upstream model, fallback chain}` | Pure function of config; no I/O |
| **Semantic Cache** | Embed prompt, kNN lookup, serve/store | See §11 for key design, threshold, and streaming interaction |
| **Resilience** | Retry policy + per-provider circuit breaker + fallback | See §10 |
| **Provider Adapters** | Translate unified schema ⇄ provider-native schema | One adapter per provider behind a common `Provider` interface (§9); this is the seam that makes adding a provider additive, not invasive |
| **Accounting** | Token usage → cost, per request and aggregated per key | Async off the response path; uses provider-reported usage where available, falls back to a local tokenizer estimate otherwise |
| **Metrics** | Prometheus counters/histograms/gauges | See §12 for the concrete metric list |
| **Config Loader** | Load `models.yaml`, API keys, pricing table at startup | Static for v1.0 (restart to change); hot-reload is a natural v1.1 extension since config is already a pure value passed by reference |

### Core interfaces (Go)

```go
// Provider is implemented once per upstream (OpenAI, Anthropic, a local
// OpenAI-compatible server). The rest of the gateway never sees provider-
// specific types.
type Provider interface {
    ChatCompletion(ctx context.Context, req UnifiedRequest) (UnifiedResponse, error)
    StreamChatCompletion(ctx context.Context, req UnifiedRequest) (<-chan StreamChunk, error)
}

type EmbeddingBackend interface {
    Embed(ctx context.Context, text string) ([]float32, error)
}

type Cache interface {
    Lookup(ctx context.Context, scope string, embedding []float32) (*CachedResponse, bool, error)
    Store(ctx context.Context, scope string, embedding []float32, resp UnifiedResponse) error
}

type RateLimiter interface {
    Allow(ctx context.Context, key string, cost int) (allowed bool, retryAfter time.Duration, err error)
}

// CircuitBreaker state is per provider and shared across replicas via Redis
// so that one replica tripping a breaker is visible to all of them.
type CircuitBreaker interface {
    Allow(ctx context.Context, provider string) (bool, error)
    RecordResult(ctx context.Context, provider string, err error) error
}
```

`Provider` is the one interface that matters most for the "start with one
provider, extend later" plan: everything upstream of it (auth, rate limit,
router, cache, resilience) is provider-agnostic by construction, so adding
Anthropic or a local adapter later is pure addition, not refactor.

## 6. Request lifecycle — sequence detail

```mermaid
sequenceDiagram
    participant C as Client
    participant G as Gateway (HTTP/Auth/RL/Router)
    participant Ca as Semantic Cache
    participant R as Resilience (Retry+Breaker)
    participant P as Provider Adapter
    participant U as Upstream API

    C->>G: POST /v1/chat/completions
    G->>G: auth + rate limit check
    G->>Ca: lookup(embedding)
    alt cache hit
        Ca-->>C: cached response (reconstructed as stream if requested)
    else cache miss
        Ca->>R: continue
        R->>R: breaker check for target provider
        alt breaker open, no fallback
            R-->>C: 503 upstream unavailable
        else breaker closed/half-open
            R->>P: translate + dispatch
            P->>U: provider-native request
            alt retryable failure (timeout/429/5xx)
                U-->>P: error
                P->>P: backoff, retry (bounded)
                P->>U: retry
            end
            U-->>P: response / SSE stream
            P-->>C: relayed response
            P->>Ca: store(embedding, response)
            P->>G: record usage → accounting
        end
    end
```

## 7. Data model / config schema

```yaml
# models.yaml — routing table
routes:
  - model: gpt-4o                # what clients send in "model"
    provider: openai
    upstream_model: gpt-4o
    fallback: []                  # no fallback: fail if openai is down
  - model: claude-fast
    provider: anthropic
    upstream_model: claude-sonnet-5
    fallback: [local-llama]        # fall back to a local model on outage
  - model: local-llama
    provider: local
    upstream_model: llama-3.1-70b
    endpoint: http://vllm-internal:8000/v1

providers:
  openai:
    api_key_env: OPENAI_API_KEY
    base_url: https://api.openai.com/v1
  anthropic:
    api_key_env: ANTHROPIC_API_KEY
    base_url: https://api.anthropic.com
  local:
    base_url: http://vllm-internal:8000/v1   # OpenAI-compatible, no key needed
```

```yaml
# pricing.yaml — $ per 1M tokens, used by accounting
openai:
  gpt-4o: { input: 2.50, output: 10.00 }
anthropic:
  claude-sonnet-5: { input: 3.00, output: 15.00 }
local:
  llama-3.1-70b: { input: 0, output: 0 }   # self-hosted: compute cost, not metered
```

API keys are stored as `{key_hash, tenant_id, rate_limit_tier, allowed_models}`
records — hashed, not plaintext — loaded at startup (Redis or a flat file for
v1.0; a proper key-management service is out of scope).

## 8. API design

Single unified endpoint, OpenAI wire-compatible:

```
POST /v1/chat/completions
Authorization: Bearer <gateway-api-key>
Content-Type: application/json

{
  "model": "claude-fast",
  "messages": [{"role": "user", "content": "..."}],
  "stream": true
}
```

Response shape matches OpenAI's chat completion / SSE chunk format exactly,
regardless of which provider served it — that's the point of the unified
schema: existing OpenAI SDKs work against the gateway by only changing the
base URL. Gateway-specific errors (auth, rate limit, breaker-open,
no-route-for-model) use OpenAI's error envelope shape with an added
`gateway_reason` field so callers can distinguish "the provider said no" from
"the gateway said no" without parsing prose.

## 9. Concurrency & backpressure

- One goroutine per request (standard `net/http` model); `context.Context`
  carries request-scoped identity, deadline, and cancellation from the client
  connection all the way down to the provider HTTP call — a client
  disconnect cancels the upstream call instead of leaking it.
- Each provider adapter owns a bounded worker pool / semaphore limiting
  concurrent in-flight requests to that upstream. When saturated, new
  requests to that provider fail fast with 503 rather than queueing
  unboundedly — queueing depth is a memory leak waiting to happen under
  sustained upstream slowness.
- Explicit timeouts at every hop: client-facing request timeout, per-attempt
  provider timeout (shorter than the request timeout, to leave room for a
  retry), and a Redis operation timeout (cache/rate-limit/breaker calls must
  never be allowed to block the request indefinitely — a Redis hiccup
  degrades to "treat as cache miss" / "treat as not rate limited by this
  layer," not a hung request).

## 10. Resilience strategy

- **Retries**: bounded attempts (default 2 retries = 3 total attempts),
  exponential backoff with jitter, only on retryable classes (timeout, 429,
  5xx) — never on 4xx client errors.
- **Circuit breaker**: per provider, three states (closed → open on
  consecutive-failure or error-rate threshold → half-open after a cool-down
  → closed again on a successful probe). State lives in Redis so all
  replicas see the same breaker state — one replica tripping a breaker
  should stop all replicas from hammering a dying provider, not just itself.
- **Fallback routing**: a route can declare a fallback chain (see
  `models.yaml`). When the primary's breaker is open, the router dispatches
  to the next entry in the chain instead of failing the request outright.
  Fallback is opt-in per route, since silently serving a different model
  than the one requested is a real behavior change some callers won't want.

## 11. Semantic caching

- **Embedding**: pluggable backend (`EmbeddingBackend` interface) — either an
  in-process local model or a call to a provider's embedding endpoint.
  Configurable per deployment; local avoids the extra network hop and cost
  on every request, provider-based is simpler to stand up.
- **Lookup**: kNN similarity search against a Redis-backed vector index,
  scoped by `(route, tenant)` so one tenant never gets served another
  tenant's cached answer, and a cache entry for one model/route never leaks
  into another. Above a configurable cosine-similarity threshold → hit.
- **Storage**: on a miss, the full response is embedded and stored
  asynchronously with a TTL after the response completes — never on the
  client's critical path.
- **Streaming interaction**: for a streaming request, the cache still stores
  the fully-assembled response once the stream completes. On a subsequent
  cache-hit streaming request, the gateway reconstructs an artificial SSE
  stream from the stored response (chunked at the token/word level) so
  streaming clients get the same wire behavior whether the answer came from
  cache or from a live provider call.
- **Correctness note**: semantic caching is a deliberate accuracy/cost
  trade-off — it changes the product behavior (a "similar enough" prompt can
  get a stale/approximate answer), so it's route-configurable (on/off,
  threshold, TTL) rather than a global always-on default.

## 12. Observability

**Prometheus metrics (v1.0 set):**
- `gateway_requests_total{provider,model,status,cache}` — counter
- `gateway_request_duration_seconds{provider,model,cache}` — histogram
- `gateway_upstream_duration_seconds{provider,model}` — histogram (provider round-trip only, isolates gateway overhead from provider latency)
- `gateway_tokens_total{provider,model,direction}` — counter (`direction` = input/output)
- `gateway_cost_usd_total{provider,model,tenant}` — counter
- `gateway_cache_hit_ratio{route}` — derived from hit/miss counters
- `gateway_retries_total{provider}` / `gateway_breaker_state{provider}` — counter / gauge (0=closed,1=half-open,2=open)
- `gateway_rate_limited_total{tenant}` — counter

**Logging**: structured (JSON), one line per request with request ID, tenant,
model, provider, cache outcome, retry count, latency, and status — enough to
reconstruct the sequence diagram in §6 for any single request from logs
alone.

**Health**: `/healthz` (process liveness) separate from `/readyz` (Redis
reachable, config loaded) so a load balancer can distinguish "restart me"
from "don't route to me yet."

## 13. Security

- API keys hashed at rest; comparison is constant-time.
- Provider credentials loaded from environment/secret store, never logged,
  never echoed in error responses.
- Rate limiting doubles as basic abuse prevention, independent of upstream
  provider quotas.
- All upstream calls over TLS; the gateway itself expects to sit behind TLS
  termination (load balancer or sidecar) rather than terminating TLS itself
  in v1.0.

## 14. Scalability & deployment

The gateway binary is fully stateless — every replica reads the same config
and talks to the same Redis, so scaling out is "start another replica behind
the load balancer," no coordination protocol needed. Redis is the only
external dependency for v1.0, which keeps the deployment footprint to
`gateway replicas + one Redis` (a single managed Redis is enough to start;
sizing/HA for Redis itself is an operational concern noted here but out of
scope for the gateway's own design).

## 15. Proposed repo layout

```
cmd/gateway/            # main package, wiring/DI, config load, server start
internal/
  auth/                 # API key validation, identity
  ratelimit/            # token bucket, Redis Lua scripts
  router/                # model -> provider routing table
  cache/                 # semantic cache: lookup/store, Redis vector index
  embedding/              # EmbeddingBackend implementations (local, provider)
  resilience/             # retry policy, circuit breaker
  providers/
    provider.go           # Provider interface + UnifiedRequest/Response types
    openai/
    anthropic/
    local/                # generic OpenAI-compatible adapter
  accounting/             # usage -> cost
  metrics/                # Prometheus registration/instrumentation
  config/                 # config file schema + loader
pkg/                      # anything intended for external reuse (likely empty at v1.0)
```

## 16. Build order / milestones

1. **Single-provider skeleton**: HTTP/SSE server, config loader, OpenAI
   adapter only, no auth/cache/resilience yet — prove the unified
   request/response shape and streaming pass-through end to end.
2. **Auth + rate limiting**: API keys, Redis-backed token bucket.
3. **Accounting + metrics**: token/cost tracking, Prometheus endpoint — get
   observability in before adding more moving parts.
4. **Resilience**: retries, circuit breaker, single-provider first (breaker
   trips → fail fast, no fallback yet).
5. **Second provider + router + fallback chain**: add Anthropic, prove the
   `Provider` interface holds up unchanged, wire fallback routing.
6. **Semantic cache**: embedding backend, Redis vector index, cache hit/miss
   path, streaming reconstruction from cache.
7. **Local/self-hosted adapter**: generic OpenAI-compatible adapter, proving
   "any OpenAI-compatible endpoint" works with zero gateway changes.

Each milestone is independently demoable and benchmarkable — which lines up
well with "generates honest writing material" from the project brief:
latency overhead can be measured starting at milestone 1, cache economics at
milestone 6.

## 17. Trade-offs considered

- **Unified API vs. provider-native passthrough**: unified was chosen because
  it's what makes routing/failover meaningful — passthrough-per-provider
  would mean the client already has to know which provider it's calling,
  defeating the point of a gateway. Cost: schema translation code per
  provider, and inevitable lowest-common-denominator gaps for
  provider-specific features (handled by passing through a provider-specific
  `extra` field rather than trying to model every feature).
- **Redis vs. in-memory state**: Redis was chosen specifically because it's
  required for multi-replica correctness (shared rate limit, shared breaker
  state, shared cache) — an in-memory version would only be correct as a
  single instance, which conflicts with the horizontal-scalability
  requirement in §3.
- **Embedding-based semantic cache vs. exact-match**: exact-match is simpler
  and has zero correctness risk, but doesn't demonstrate anything interesting
  about caching economics for LLM traffic, where near-duplicate prompts are
  the common case. The risk (serving a "close enough" stale answer) is
  mitigated by making it opt-in per route with a tunable threshold, not a
  blanket default.
- **Retries + circuit breaker in the gateway vs. relying on a service mesh**:
  keeping resilience logic in-process (rather than delegating to
  Envoy/Istio-style retries) keeps the gateway deployable as a single binary
  with no mesh dependency, and lets retry/breaker decisions be
  provider-aware (e.g., don't retry a 400, do treat a specific Anthropic
  overload error as retryable) in a way a generic mesh policy can't easily
  express.

## 18. Open questions / future work

- Config hot-reload (currently restart-to-change).
- Multi-region / active-active (currently single-region, multi-replica).
- Per-tenant billing integration beyond internal cost accounting.
- Prompt-injection-aware caching (should semantically identical but
  differently-trusted prompts ever share a cache entry?).
- Admin API/UI for managing routes and keys without editing YAML.
