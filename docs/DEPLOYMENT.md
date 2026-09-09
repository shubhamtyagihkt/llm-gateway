# Running the gateway

This guide covers the current single-process version of the gateway. It
supports OpenAI-compatible providers, including Groq, and stores rate-limit,
cache, accounting, and circuit-breaker state in process memory.

## Local development

### 1. Configure credentials

Copy the example environment file and set a provider key plus a separate
gateway key. The gateway key is what your applications use; the provider key
is kept only by the gateway.

```sh
cp .env.example .env
```

For Groq, set these values in `.env`:

```sh
GROQ_API_KEY=gsk_your_groq_key
GATEWAY_API_KEYS='local:change-this-to-a-long-random-value'
```

Load them into the current shell:

```sh
export $(grep -v '^#' .env | xargs)
```

`GATEWAY_API_KEYS` is a comma-separated list of
`tenant_id:gateway_api_key[:model1|model2]` entries. An omitted model list
allows every configured route. Do not reuse a provider API key as a gateway
key.

### 2. Start the gateway

```sh
make run
```

The default listen address is `:8081`. Override it with `GATEWAY_ADDR`, or
pass `-addr` directly to the binary.

### 3. Send a Groq request through the gateway

The included `groq-gpt-oss-20b` route maps to Groq's
`openai/gpt-oss-20b` model.

```sh
curl http://localhost:8081/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer change-this-to-a-long-random-value' \
  -d '{
    "model": "groq-gpt-oss-20b",
    "messages": [{"role": "user", "content": "Explain what an LLM gateway does."}]
  }'
```

Add `"stream": true` to receive an SSE stream. Check service endpoints with
`/healthz`, `/readyz`, and `/metrics`.

## Production deployment

Build a versioned binary with `make build`, run it as a non-root user, and
put it behind a TLS-terminating load balancer or reverse proxy. The gateway
expects HTTPS to terminate before it; do not expose an unauthenticated public
listener.

Inject `GROQ_API_KEY` and `GATEWAY_API_KEYS` from a secret manager, Kubernetes
Secret, or your platform's protected environment variables. Do not commit
`.env` files, pass credentials in command lines, or log them. Rotate gateway
keys and provider keys independently.

Use a provider-specific configuration file in production, for example:

```yaml
routes:
  - model: chat-fast
    provider: groq
    upstream_model: openai/gpt-oss-20b

providers:
  groq:
    api_key_env: GROQ_API_KEY
    base_url: https://api.groq.com/openai/v1
```

Start it with explicit immutable config paths:

```sh
./bin/gateway \
  -addr :8081 \
  -models /etc/llm-gateway/models.yaml \
  -pricing /etc/llm-gateway/pricing.yaml
```

Configure liveness probes against `/healthz` and readiness probes against
`/readyz`. Scrape `/metrics` only from your internal monitoring network.
Set CPU and memory limits, alert on 5xx responses and upstream latency, and
use graceful `SIGTERM` shutdown during rollout.

### Important current scaling constraint

This release uses in-memory rate-limit buckets, cache entries, accounting
records, and circuit-breaker state. Run **one replica** in production unless
you accept per-replica behavior. Horizontal production scaling requires the
planned Redis-backed implementations so every replica shares these decisions.

### Configuration and model updates

Configuration is read only at startup. Validate configuration in CI, deploy it
with the binary, and restart the process to apply model, key-reference, price,
or routing changes. Use provider model IDs from the provider's current
documentation; this gateway's public model name can remain stable even if the
underlying provider model changes.
