# gin-boilerplate

A Go service skeleton that is finished when you can clone it, delete `internal/example`,
write one business module, and deploy the result to Kubernetes without writing any
infrastructure yourself.

Everything below already exists. Nothing here is aspirational.

## Requirements

- Go 1.26.6 (the toolchain is pinned in `go.mod`; CI reads it from there)
- Postgres, Redis and MinIO reachable from wherever the process runs
- Optional tools, all installed with `go install`:
  - `air` for hot reload — `github.com/air-verse/air`
  - `swag` v1.16.4 for the OpenAPI spec — `github.com/swaggo/swag/cmd/swag`
  - `migrate` for the CLI migration targets — `github.com/golang-migrate/migrate/v4/cmd/migrate`
  - `golangci-lint` v2.12.2

## Quick start

```sh
cp .env.example .env      # then fill POSTGRES_USER/PASSWORD and MINIO_ACCESS_KEY/SECRET_KEY
make migrate-up           # DB_URL is derived from .env by the Makefile
make dev                  # or: go run ./cmd/server
```

The public API listens on `PORT` (4000 in `.env.example`), the admin listener on
`ADMIN_PORT` (4001). In development `/` redirects to `/swagger/index.html`.

`make help` lists every target.

## What runs where

Two `http.Server`s, two ports, one process. The split is the point: nothing on the admin
listener is ever reachable through the Service, so metrics and pprof need no auth of their own.

**Public listener — `PORT`**

| Route | Notes |
| --- | --- |
| `/api/v1/...` | Every module mounts here. Modules never spell the version prefix themselves. |
| `/` and `/swagger/*any` | Development only. Absent when `ENV=production`. |

**Admin listener — `ADMIN_PORT`**

| Route | Notes |
| --- | --- |
| `/health/live` | Always 200 while the process is up. Liveness. |
| `/health/ready` | 200 when every checker passes, 503 while draining or when one is down. |
| `/metrics` | Prometheus text format, own registry, Go and process collectors included. |
| `/debug/pprof/...` | Explicit routes, index at `/debug/pprof/`. |

The admin engine carries only `Recovery()` — no request ID, no tracing, no metrics on itself.

## Request lifecycle

Two plain `http.Handler` wrappers sit outside gin, then the engine's middleware chain runs
in this order:

```
MaxBody          -> http.MaxBytesReader with HTTP_MAX_BODY_BYTES
  Timeout        -> http.TimeoutHandler with HTTP_HANDLER_TIMEOUT
    RequestID    -> X-Request-Id, generated when absent or malformed
    otelgin      -> only when TRACING_ENABLED, /swagger excluded
    Logger       -> one line per request, 5xx at Warn
    Metrics      -> duration histogram + in-flight gauge
    Recovery     -> panic to 500, broken pipe to a Warn and an abort
    Auth         -> only when AUTH_ENABLED
    RateLimit    -> only when RATELIMIT_ENABLED
      handler
```

`Timeout` sits outside gin because `http.TimeoutHandler` writes its own response and gin
never sees it. That is also why `Timeout` sets `X-Request-Id` itself — a request that dies
on the deadline still carries a correlatable id, and the body is the same error envelope.

Its response is rewritten from 503 to **504** by a `timeoutWriter`, and the metrics and log
middleware both re-read the status from `reqctx.TimedOut` so a timed-out request is never
recorded as whatever the handler had written.

## Conventions

These are decided. Treat a violation as a regression.

**Modules register themselves.** A module implements `router.Registrar` — `Prefix() string`
and `RegisterRoutes(g *gin.RouterGroup)` — and `router` never imports a module. Each module
gets its own subgroup, so a module-local `g.Use(...)` cannot leak into a sibling. Duplicate
prefixes panic at construction.

**Public routes are declared, not configured.** A module may also implement
`router.PublicRouter` and return entries like `"GET /examples/:id"`. `router` turns those
into full paths and hands them to `middleware.Auth` as a skip predicate. A declared route
that matches nothing registered panics at startup — a typo cannot silently leave a route
guarded, or silently open one.

**One response envelope.** Success is `{"data": ...}`, with `{"data": ..., "meta": {...}}`
for paginated lists. Errors are `{"error": {"code", "message", "details?", "request_id"}}`.
Health reports are the one deliberate exception: raw, unenveloped, because probes and
monitoring want the plain shape.

**`response.Error` is the only funnel, and the only place a 5xx is logged.** Logging in a
service or a middleware as well produces two entries for one error. 4xx is never logged at
error level — bad client input is normal traffic, not an incident.

**`apperror.Details` is client-visible; `cause` is not.** `cause` is unexported so
`encoding/json` cannot reach it. Never put SQL, stack traces or internal identifiers in
`Details`. `apperror.Internal` takes no message on purpose.

**Never hand a `*gin.Context` to a service.** It satisfies `context.Context` but its
`Done()` is nil unless `ContextWithFallback` is set, so cancellation is lost silently.
Always `c.Request.Context()`.

**Two validation tags, one engine.** `validation.New(tag)` builds the validator and its
translator; config uses `validate:"..."` over `mapstructure` names, request DTOs use gin's
`binding:"..."` over `json` names. `bind.Error` turns a binding failure into either a
`VALIDATION_FAILED` with per-field details, or a `PAYLOAD_TOO_LARGE` when the body tripped
`MaxBody`.

**`internal/http/reqctx` exists to break an import cycle** between the middleware that
writes the request id and the response package that reads it. Its key type is `ctxKey int`
with iota — `struct{}` keys would collide, since all zero-size values of a type are equal.

## Errors

`apperror.Code` maps to a status in one table:

| Code | Status |
| --- | --- |
| `VALIDATION_FAILED` | 422 |
| `UNAUTHORIZED` | 401 |
| `FORBIDDEN` | 403 |
| `NOT_FOUND` | 404 |
| `CONFLICT` | 409 |
| `PAYLOAD_TOO_LARGE` | 413 |
| `RATE_LIMITED` | 429 |
| `CANCELED` | 499 |
| `INTERNAL` | 500 |
| `UNAVAILABLE` | 503 |
| `DEADLINE_EXCEEDED` | 504 |

A service translates its own sentinel errors at its boundary — see `example.mapError` — so a
handler only ever calls `response.Error(c, err)`.

## Observability

**Logs** are `slog`, text in development and JSON in production, level from `LOG_LEVEL`.
A `logging.ContextHandler` wraps the chosen handler and stamps `request_id`, and `trace_id`
plus `span_id` when a span is in the context. Every log line carries `service` and `version`.

**Metrics** are `http_request_duration_seconds` (method, path, status) and
`http_requests_in_flight`. `path` is `c.FullPath()`, so it is the route template, not the
raw URL — unmatched requests collapse into the label `unmatched` and cannot blow up
cardinality.

**Traces** go out over OTLP/HTTP to `TRACING_ENDPOINT`, sampled by
`ParentBased(TraceIDRatioBased(TRACING_SAMPLE_RATIO))`. gorm, redis and the outbound HTTP
client are all instrumented, and `otel.SetErrorHandler` routes exporter failures to a Warn
rather than to stderr. Health checks run under a fixed, non-recording span context so probe
traffic never fills the backend.

**Profiles** are off by default: `PPROF_BLOCK_PROFILE_RATE` and
`PPROF_MUTEX_PROFILE_FRACTION` are both 0. `/debug/pprof/block` still answers 200 with a
valid, empty profile when the rate is 0 — that silent lie is exactly why the two keys exist.

## Auth

Off by default. `AUTH_ENABLED=true` requires `AUTH_JWKS_URL`, `AUTH_ISSUER` and
`AUTH_AUDIENCE`; `AUTH_ALGORITHMS` defaults to `RS256` and is restricted to RS/ES families,
so `none` and the HMAC confusion attack are unreachable by configuration.

The verifier fetches a JWK set, refreshes it every 15 minutes, and validates issuer,
audience, expiry (required) and algorithm with 30s of leeway. The subject lands in the
request context and shows up as `sub` on every log line for that request.

Two things worth knowing:

- **The 401 body never says why.** Which check failed is written server-side at `Debug`
  level with the route and the error, and nothing else. Telling the caller which half of a
  forged token to fix next is a gift to an attacker. `LOG_LEVEL=debug` is the diagnostic
  path — a restart, not a release.
- **The verifier is also a health checker.** `Ping` fails while the key set is empty, so a
  pod that cannot reach the identity provider never becomes ready. If the provider is
  unreachable at verification time, the error becomes `UNAVAILABLE` (503), not 401 — a
  client is not told its valid token is invalid because of an outage on this side.

Authorization is not here and will not be. Whether a subject may perform an operation is
domain knowledge and belongs in the module's service layer. `apperror.Forbidden` is waiting.

## Rate limiting

Off by default. `RATELIMIT_ENABLED=true` with `RATELIMIT_RPS` and `RATELIMIT_BURST` puts a
Redis token bucket in front of every route.

The key is the authenticated subject when there is one, and `ClientIP()` otherwise, both
namespaced by `SERVICE_NAME`. Since the bucket lives in Redis it is shared across replicas —
the limit is per service, not per pod.

**It fails open.** When Redis is unreachable the request is served and a single Warn is
logged; the next success logs a matching "recovered". Deliberate: a limiter outage should
not become a service outage. The consequence is that a Redis incident silently removes the
limit, which is why the recovery pair is logged at all.

Responses carry `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset`, and a 429
adds `Retry-After` with a floor of 1 second.

`ClientIP()` is only trustworthy once `TRUSTED_PROXIES` is right — see POST-DEPLOYMENT.md,
because getting it wrong puts every anonymous caller in one bucket.

## Outbound HTTP

`internal/httpclient` is the way out. One `Client` per downstream, built from
`OutboundConfig` and a base URL, closed by the app on shutdown.

The transport stack, outermost first: retry, circuit breaker, request-id propagation,
`otelhttp`. So a retry is counted once by the breaker per attempt, and every attempt carries
both the trace context and the inbound `X-Request-Id`.

- Retries are bounded by `OUTBOUND_MAX_ATTEMPTS` (1–5) and only apply to idempotent methods —
  GET, HEAD, PUT, DELETE, OPTIONS. A POST is never repeated. Backoff is exponential from
  `OUTBOUND_RETRY_BASE_DELAY` with jitter, and a `Retry-After` header wins over it, capped at
  30s.
- `OUTBOUND_TIMEOUT` is **per attempt**, not per call. Budget accordingly: three attempts of
  5s plus backoff is a worst case near 16s.
- The breaker opens on `OUTBOUND_BREAKER_FAILURES` *consecutive* failures and half-opens
  after `OUTBOUND_BREAKER_RESET`. An open breaker is not retried — it fails immediately
  rather than spending the attempt budget on a downstream that is already known to be down.
- Redirects are never followed: `CheckRedirect` returns `ErrUseLastResponse`, so a 302 is a
  response to handle, not a silent second request to an unvetted host.
- Response bodies are read through a 4 MiB `LimitReader`.
- Transport and status failures come back as `apperror` values, so a downstream 404 reaching
  a handler unhandled becomes a 404, not a 500.

## Configuration

Every key is read by viper from `.env` (optional) and then the environment, and the whole
struct is validated once at startup. **A bad value stops the process** — there is no
"warn and continue", and the failure message lists every offending field by its env name.

Ordering constraints are enforced too, not just ranges:
`HTTP_READ_HEADER_TIMEOUT <= HTTP_READ_TIMEOUT <= HTTP_WRITE_TIMEOUT`,
`HTTP_HANDLER_TIMEOUT < HTTP_WRITE_TIMEOUT`, `SHUTDOWN_DRAIN_DELAY <= SHUTDOWN_TIMEOUT`,
`POSTGRES_MAX_IDLE_CONNECTIONS <= POSTGRES_MAX_OPEN_CONNECTIONS`, and `ADMIN_PORT != PORT`.

Secrets are typed `config.Secret`, whose `String`, `GoString` and `MarshalJSON` all return
`[REDACTED]`. A config struct cannot be logged or serialised into a leak by accident;
`Reveal()` is the single deliberate exit.

`.env.example` is the full list and is kept honest by a test. The keys that have no safe
default and must be set: `POSTGRES_USER`, `POSTGRES_PASSWORD`, `MINIO_ACCESS_KEY`,
`MINIO_SECRET_KEY`.

## Migrations

SQL files in `migrations/`, `//go:embed`-ed into the binary, applied by the binary itself:

```sh
/server migrate      # what the init container runs
make migrate-up      # the same thing through the migrate CLI, from .env
make migrate-create name=create_orders_table
```

Embedding is what makes the init container work without shipping a second image or mounting
a volume. A test asserts every `.sql` on disk is embedded, so a migration added and
forgotten fails the build instead of a deploy.

One thing to know before you delete `internal/example`: `//go:embed *.sql` refuses to
compile when the last `.sql` file is gone, and the embed test fails on an empty directory by
design. Write the replacement migration first, delete `000001` second.

## Adding a module

1. `internal/<name>/` with `model.go`, `dto.go`, `repository.go`, `service.go`,
   `handler.go`, `route.go` — `internal/example` is the shape, and it exercises Postgres,
   Redis, MinIO and an outbound call so you can see every seam.
2. Service dependencies are **interfaces declared in the service file**, not imported
   structs. That is what makes `service_test.go` need no containers.
3. Handlers bind, call, and hand errors to `response.Error`. Nothing else.
4. Sentinel errors are translated in one `mapError` at the service boundary.
5. Register the handler in `app.buildModules` — one line in the `api` slice.
6. Add the package to the `swag init -d` list in `make/dev.mk`. If you forget,
   `cmd/server/docs_test.go` fails: it walks the repo for `@Router` annotations and checks
   the target lists every annotated package and no stale ones.

Deleting `internal/example` is the intended first act on a fresh clone. It touches
`app.buildModules`, `make/dev.mk`, the migration, and `DOWNSTREAMS_EXAMPLE_URL`.

## Tests

```sh
make test             # unit
make test-race        # what CI runs; CGO_LDFLAGS is set for you on macOS
make test-integration # build tag `integration`, real containers via testcontainers
make lint             # config verify + 18 linters
make ci               # check, test-race, lint, docs-check — CI's order exactly
```

Unit tests need nothing running. The integration test brings up Postgres, Redis and MinIO
through testcontainers and exercises `app.New` and shutdown for real; it is behind the
`integration` tag and has its own CI job.

## CI

- **ci.yml** — build, vet, race tests, lint, `docs-check`, and a container build, on every
  push to main and every PR. `docs-check` regenerates the spec and fails on any diff, so a
  hand-edited `docs/` cannot survive.
- **image.yml** — builds on PRs, and on a `v*` tag pushes multi-arch to GHCR. Before pushing
  it runs the image once and greps the startup log for the version it was built with, so a
  broken `-ldflags` cannot ship.
- **security.yml** — govulncheck weekly and on every PR. Dependabot covers Go modules,
  GitHub Actions and Docker.

## Deploying

`deploy/` holds a ConfigMap, a Secret example, a Service and a Deployment with the migration
init container, both probes, a read-only root filesystem and a non-root user.

```sh
cp deploy/secret.yaml.example deploy/secret.yaml   # gitignored
kubectl apply -f deploy/
```

**Read POST-DEPLOYMENT.md before the first apply.** It carries the pre-flight items, the
values only a live cluster can supply, and the failure modes that are invisible until they
are not.
