# Gin Boilerplate

Boilerplate for a RESTful service in Go. This repository provides infrastructure — no business modules are included.

| Component | Role |
| --- | --- |
| Gin | HTTP framework; two separate engines — public and admin |
| Postgres | Required. Dialed at startup; the process exits if unreachable. |
| Redis, MinIO, RabbitMQ | Optional (`REDIS_ENABLED`, `MINIO_ENABLED`, `RABBITMQ_ENABLED`) |
| OpenTelemetry, Prometheus | Cross-cutting, always installed; OTLP/HTTP traces when an endpoint is set, private Prometheus registry on the admin port |
| Kubernetes | Deploy artifacts under `deploy/`, validated by kubeconform in CI |

- Go 1.26.6, module `gin-boilerplate`
- Latest release: `v0.2.0` (image at `ghcr.io/yudha-dlesmana/gin-boilerplate`)

---

## Contents

| Package | Contains |
| --- | --- |
| `cmd/server` | entry point: loads config and runs the server or applies migrations; swagger annotations |
| `internal/app` | wiring: dials connections, builds modules, opens both listeners, shuts down in reverse order |
| `internal/config` | settings: loads .env and env vars, validates at startup, exposes derived values |
| `internal/http/router` | routing: builds the public and admin engines, mounts modules behind the `Registrar` contract |
| `internal/http/middleware` | request pipeline: RequestID, Logger, Recovery, Auth, RateLimit, Timeout, MaxBody |
| `internal/http/bind` | request binding: configures the validator at startup, maps binding failures to `apperror` |
| `internal/validation` | validation rules: configures the validator and its translator, registers the custom rules and their messages |
| `internal/http/response` | response envelope: writes success and error bodies, maps `apperror` to status, logs 5xx once |
| `internal/http/reqctx` | request context: carries the request id and subject through `context.Context` |
| `internal/apperror` | domain errors: defines the codes and constructors, maps them to HTTP status |
| `internal/infra` | connections: dials Postgres, Redis, MinIO, and RabbitMQ at startup |
| `internal/transaction` | database transactions: runs a closure in one transaction, carries it through `context.Context` |
| `internal/messaging` | message broker: redials on its own, publishes with confirms, consumes into handlers with a DLQ |
| `internal/auth` | token verification: fetches JWKS, verifies bearer tokens, doubles as the `jwks` health check |
| `internal/httpclient` | outbound calls: retries idempotent requests, trips a circuit breaker, maps failures to `apperror` |
| `internal/health` | readiness: probes dependencies in parallel, serves the live and ready endpoints, reports draining |
| `internal/metrics` | instrumentation: owns a private Prometheus registry, implements the recorder interfaces other packages declare, exposes `/metrics` |
| `internal/tracing` | trace export: installs the sampler and propagator, adds the OTLP/HTTP exporter when an endpoint is set, counts every span it ships |
| `internal/profiling` | pprof: serves `net/http/pprof` on the admin port, applies the configured profile rates |
| `internal/logging` | log setup: picks level and format, installs the global logger, adds request id and trace ids from the context |
| `migrations` | schema history: golang-migrate SQL files, embedded into the binary |
| `docs` | generated OpenAPI: rebuilt from the swag annotations, never edited by hand |
| `deploy` | Kubernetes manifests: Deployment, Service, Ingress, PDB, PodMonitor, PrometheusRule; ConfigMap and Secret kept as untracked examples |
| `make` | Makefile targets: split by topic — go, db, docker, k8s, dev, ci |

Every package that carries tests keeps them in a `test/` subfolder — `docs` is the one exception, being generated. See [Test layout](#test-layout).

---

## Running locally

### Prerequisites

- Go 1.26.6+
- Docker — the integration tests run real dependencies through Testcontainers; the `image-*` targets need a daemon as well

CLI tools, installed with `go install` into `$(go env GOPATH)/bin`:
```sh
go install github.com/air-verse/air@latest                                        # hot reload
go install github.com/swaggo/swag/cmd/swag@v1.16.6                                # OpenAPI docs
go install -tags 'pgx5' github.com/golang-migrate/migrate/v4/cmd/migrate@v4.19.1  # schema migrations; build tag compiles the driver in
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2         # linters and formatters
go install github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0                    # manifest validation
```

Verify the installed versions:
```sh
for t in air swag migrate golangci-lint kubeconform; do
  printf '%-14s ' "$t"
  go version -m "$(command -v "$t")" | awk '$1=="mod"{print $2, $3; exit}'
done

migrate -help 2>&1 | grep 'Database drivers'
```

### Steps

```sh
cp .env.example .env
# fill in POSTGRES_USER, POSTGRES_PASSWORD, and the credentials of the infra you keep enabled
make migrate-up
make dev          # air, hot reload; or: go run ./cmd/server
```

.env.example enables every optional feature. Turning one off means clearing its whole group — delete those lines or leave them empty; a leftover value fails the boot. Do not blank a key that leans on a default, though: a value read from .env outranks the default, so `LOG_LEVEL=` fails validation where a missing line would have passed.

With `ENV=development`, `http://localhost:4041/` redirects to the Swagger UI.

A quick look at the admin port ([Two ports](#two-ports)):

```sh
curl -s localhost:4040/health/ready | jq
curl -s localhost:4040/metrics | head
```

### Makefile targets

```
help              # show available targets
ci                # run every check CI runs, in the same order
check             # compile + static analysis
test              # run unit tests
test-race         # run unit tests with the race detector
test-integration  # integration test against throwaway containers
test-bench        # publish round-trip against a throwaway broker
test-layout       # fail if a test file sits outside its package's ./test
lint              # golangci-lint over everything
tidy              # clean go mod
docs              # regenerate OpenAPI spec into ./docs
docs-check        # fail if docs/ is stale or hand edited
dev               # run server with hot reload
migrate-create    # create a new migration: make migrate-create name=create_xxx_table
migrate-up        # apply all migrations
migrate-down      # roll back the last migration
migrate-version   # print the current schema version
image             # build the container image
image-run         # run the image on the shared infra network
image-shell       # open a shell inside the image
image-stop        # stop the container with SIGTERM and let it drain
manifests         # validate deploy/ against the Kubernetes schemas
cluster-up        # create the local kind cluster and install ingress-nginx
ingress-install   # install ingress-nginx into the local cluster and wait for it
cluster-down      # delete the local kind cluster
```

The Makefile assembles `DB_URL` from `.env` — override it only to reach a different database.

`make image-run` loads two env files: `.env` for the values, then `.env.docker` to repoint the infra hosts (`postgres`, `redis`, `rabbitmq`, `minio`, `jaeger`) at their Docker network names.

### Test layout

Every `_test.go` file lives in its package's `test/` subfolder and runs from outside the package (`package xxx_test`). Whatever needs the internals goes through `export_bridge.go` — a file behind the `testbridge` build tag that re-exports private identifiers, so it never reaches a production build:

```go
//go:build testbridge

package router

import "github.com/gin-gonic/gin"

const (
	APIBasePath        = apiBasePath
	MaxMultipartMemory = maxMultipartMemory
)

func NewEngine(opts Options) (*gin.Engine, error) { return newEngine(opts) }

func PublicRoutes(base string, mods []Registrar) map[string]struct{} {
	return publicRoutes(base, mods)
}
```

The bridge wraps the private identifiers in the same package rather than promoting them, so the package's public surface depends on the build tag.

---

## Two ports

The service listens on two ports: a public port carrying the business modules, and an admin port carrying the operational endpoints — health probes, metrics, and pprof — which **must not** be exposed publicly.

**Public port (`PORT`, default 4041)**

- `/api/v1/...` — business modules
- `/` and `/swagger/*any` — only when `ENV=development`

**Admin port (`ADMIN_PORT`, default 4040)**

- `GET /health/live` — `{"status":"up"}` while the process is alive
- `GET /health/ready` — probes every dependency
- `GET /metrics` — Prometheus
- `GET /debug/pprof/...` — the full `net/http/pprof` set

The admin engine runs `Recovery()` alone — no auth, no rate limit, no trusted proxies. In Kubernetes the admin port stays out of the Service; PodMonitor scrapes the pod directly.

---

## Request flow

Handlers are wrapped from the outside in:

```
MaxBody(HTTP_MAX_BODY_BYTES)
  └─ Timeout(HTTP_HANDLER_TIMEOUT)
       └─ gin.Engine
            ├─ RequestID          always
            ├─ otelgin            always
            ├─ Logger             always
            ├─ Metrics            always
            ├─ Recovery           always
            ├─ Auth               when AUTH_ENABLED
            └─ RateLimit          when RATELIMIT_ENABLED
```

The order is deliberate:

- `MaxBody` wraps `Timeout` so a body over `HTTP_MAX_BODY_BYTES` is rejected before it spends any of the handler budget.
- `RequestID` runs first so every log line, span, and error body carries the same id. An incoming `X-Request-Id` is reused when it is well formed, otherwise a fresh `xid` is minted.
- `Recovery` runs inside `Metrics` so a panic is still recorded as a 500 instead of vanishing.
- `Auth` runs before `RateLimit` so the limit key can be the JWT subject rather than the IP alone.

### Envelope

Success:

```json
{ "data": { "...": "..." } }
```

Paginated (`response.Paginated`):

```json
{ "data": [], "meta": { "page": 1, "size": 20, "total": 137 } }
```

Errors, written by `response.Error`:

```json
{
  "error": {
    "code": "VALIDATION_FAILED",
    "message": "request validation failed",
    "details": [{ "field": "email", "message": "email must be a valid email address" }],
    "request_id": "cv1r8m..."
  }
}
```

`details` is limited to client-safe data. The `cause` is unexported, so it can only ever reach the log:

| Status | Body sent to the client | `cause` |
| --- | --- | --- |
| 4xx | `code`, `message`, `details` when present | never logged — a client mistake is not an incident |
| 5xx | `code`, `message` | logged once by `response.Error` as `request failed`, cause included |

### Error code → HTTP status

| Code | HTTP |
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

An unknown code falls back to 500. A request that matches no route gets the `NOT_FOUND` envelope, not Gin's default HTML.

### Auth

Active when `AUTH_ENABLED=true`. Bearer tokens are verified against a remote JWKS (`AUTH_JWKS_URL`), with `iss`, `aud`, and an algorithm from `AUTH_ALGORITHMS` all checked. The verified subject enters the context through `reqctx.WithSubject`, and handlers read it back with `reqctx.Subject(ctx)`. The verifier doubles as the `jwks` health checker, so a dead JWKS shows up in `/health/ready`.

The parser requires `exp` and allows 30 seconds of leeway; the JWKS is re-fetched every 15 minutes.

Public routes are declared by the module, not the router — see [Adding a module](#adding-a-module).

### Rate limit

Active when `RATELIMIT_ENABLED=true`, which **requires `REDIS_ENABLED=true`** — config refuses to start when Redis is off. Quota lives in Redis (`redis_rate`), keyed by the JWT subject. A request without one is recorded as `skipped` and passed along: per-origin limiting belongs to the ingress. Every response the limiter rules on carries `RateLimit-Limit`, `RateLimit-Remaining`, and `RateLimit-Reset`; a rejected one adds `Retry-After`.

When the quota check fails, `RATELIMIT_FAIL_MODE` decides what happens: `open` lets the request through with no quota applied, `closed` rejects it as `UNAVAILABLE` (503). A fail-closed rejection carries no `RateLimit-*` headers and no `Retry-After` — the limiter never answered, so every one of those numbers would be invented. Either way `ratelimit_degraded` flips to 1 and the limiter logs a warning once per transition, not per request, naming the mode it is in. Recovery is symmetric. A request whose context is already gone is recorded as `canceled` and passed along untouched, in both modes.

---

## Adding a module

Modules reach the router through the `router.Registrar` contract:
```go
type Registrar interface {
	Prefix() string
	RegisterRoutes(g *gin.RouterGroup)
}
```

Example:
```go
// internal/thing/route.go
func (h *Handler) Prefix() string { return "/thing" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/:id", h.Get)
	g.POST("", h.Create)
}
```

Register it in `internal/app/modules.go`:
```go
api: []router.Registrar{
	things.NewHandler(thingsSvc),
},
```

The router mounts them under `/api/v1/thing/...`.

**Public routes.** When auth is on but an endpoint has to stay open, the module declares it itself:
```go
func (h *Handler) PublicRoutes() []string {
	return []string{"POST " + h.Prefix()}
}
```

**Per-route limits.** A route that needs a stricter limit declares its own:
```go
func (h *Handler) LimitedRoutes() map[string]middleware.RouteLimit {
	return map[string]middleware.RouteLimit{
		"GET " + h.Prefix() + "/:id": {Rate: 10, Burst: 10, Period: time.Minute},
	}
}
```

The router validates each declaration when it builds the engine. Startup stops on:
- two modules claiming one prefix
- an entry without a method, in either map
- a route declared public that nobody registered
- a route given a quota that nobody registered
- one route limited twice
- a `Burst` below 1, which would reject every request forever
- a `Period` of zero, which would limit none

**Binding and validation.** `bind.Error` turns a binding failure into an `*apperror.Error`, which `response.Error` then writes as the envelope with the matching status:

```go
var in CreateUserInput
if err := c.ShouldBindJSON(&in); err != nil {
	response.Error(c, bind.Error(err))
	return
}
```

`bind.Error` branches on the error type: a body over the limit (`PAYLOAD_TOO_LARGE`), per-field validation failures (`VALIDATION_FAILED` with `details`), and a body that will not parse — `VALIDATION_FAILED` again, with no `details` to hand back.

Multipart uploads keep 1 MiB in memory — `MaxMultipartMemory` on the engine — and anything past that spills to a temporary file.

**Message handlers.** When RabbitMQ is enabled, register handlers in `messageHandlers()`, in `internal/app/modules.go`:

```go
func messageHandlers() map[string]messaging.Handler {
	return map[string]messaging.Handler{
		"user.created": userSvc.OnCreated,
	}
}
```

Map keys are routing keys: the consumer looks up the incoming message's routing key and runs the handler it finds. A key nobody registered is nacked to the DLQ as `unhandled`.

---

## Configuration

`config.Load` reads the environment, then `.env`, then its own defaults, and validates through `validate` struct tags and struct-level rules: any violation stops the process before anything is dialed:

```
ERROR fatal error="\n - HTTP_HANDLER_TIMEOUT must be less than WriteTimeout\n - POSTGRES_USER is a required field"
```

Two things about that line. It comes from slog's default handler, not the one `logging.Setup` installs — a config failure happens before the logger is built, so the newlines arrive escaped. And a cross-field message names the Go field it compares against (`WriteTimeout`), not the env var: the tag name function renames the field that failed, not the parameter. The feature-flag rules are unambiguous either way, since the flag is spelled out in the tag itself:

```
 - AUTH_JWKS_URL is required while AUTH_ENABLED is true
 - REDIS_PORT must stay unset while REDIS_ENABLED is false
```

Cross-field validation rules:

- `ADMIN_PORT` ≠ `PORT`
- `HTTP_READ_HEADER_TIMEOUT` ≤ `HTTP_READ_TIMEOUT` ≤ `HTTP_WRITE_TIMEOUT`
- `HTTP_HANDLER_TIMEOUT` < `HTTP_WRITE_TIMEOUT`
- `SHUTDOWN_DRAIN_DELAY` ≤ `SHUTDOWN_TIMEOUT`
- `POSTGRES_MAX_IDLE_CONNECTIONS` ≤ `POSTGRES_MAX_OPEN_CONNECTIONS`
- `RABBITMQ_RECONNECT_MAX_DELAY` ≥ `RABBITMQ_RECONNECT_BASE_DELAY`
- `TRACING_SAMPLE_RATIO` above 0 requires `TRACING_ENDPOINT` — a sampler that starts traces needs somewhere to send them. The reverse is allowed: `ParentBased` hands an inbound sampled trace to the exporter whatever the ratio, so a collector without sampling is a service that only forwards what arrives
- `RATELIMIT_ENABLED=true` requires `REDIS_ENABLED=true` — Redis stores the limiter's state
- **outbound budget** (`OUTBOUND_*`): `MAX_ATTEMPTS × TIMEOUT` plus backoff (`RETRY_BASE_DELAY`) must stay under `HTTP_HANDLER_TIMEOUT`, so retries never spend the deadline of the request they serve

The rate-limit, tracing, and outbound-budget rules compare fields across structs, which a tag cannot reach. They live in `configInvariants` and name the offending env var.

Optional features are validated with custom tags, `requiredifon` and `excludedunlesson`, which name the flag by its env var. Every `AUTH_*`, `RATELIMIT_*`, `REDIS_*`, `RABBITMQ_*`, and `MINIO_*` field must stay unset while its own `*_ENABLED` is `false`. Every field except `REDIS_PASSWORD` and `REDIS_DB` becomes mandatory once the flag is `true`. "Unset" here means the zero value, so an empty line satisfies the rule as well as a missing one.

Empty and missing part ways once a default is involved. An empty environment variable counts as unset — viper keeps `AllowEmptyEnv` off, so the default still applies — while an empty line in `.env` comes from the config file and outranks the default. The same blank means two different things depending on where it sits.

Values checked against a fixed set:

| Variable | Accepted |
| --- | --- |
| `ENV` | `development`, `production` |
| `LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `POSTGRES_SSL_MODE` | `disable`, `require`, `verify-ca`, `verify-full` |
| `AUTH_ALGORITHMS` | `RS256`, `RS384`, `RS512`, `ES256`, `ES384`, `ES512` |
| `MINIO_USE_SSL` | `true`, `false` |
| `RATELIMIT_FAIL_MODE` | `open`, `closed` |

Values checked against a range:

| Variable | Range |
| --- | --- |
| `OUTBOUND_MAX_ATTEMPTS` | 1–5 |
| `REDIS_DB` | 0–15 |
| `RABBITMQ_PREFETCH` | 1–1000 |
| `TRACING_SAMPLE_RATIO` | 0–1 |
| `HTTP_MAX_HEADER_BYTES` | ≥ 4096 |
| `HTTP_MAX_BODY_BYTES` | ≥ 1024 |
| `OUTBOUND_BREAKER_FAILURES`, `RATELIMIT_RPS`, `RATELIMIT_BURST`, `POSTGRES_MAX_OPEN_CONNECTIONS`, `REDIS_POOL_SIZE` | ≥ 1 |
| `PPROF_BLOCK_PROFILE_RATE`, `PPROF_MUTEX_PROFILE_FRACTION`, `POSTGRES_MAX_IDLE_CONNECTIONS` | ≥ 0 |

Durations are checked against a lower bound:

| Lower bound | Variable |
| --- | --- |
| 1s | `HTTP_READ_HEADER_TIMEOUT`, `HTTP_READ_TIMEOUT`, `HTTP_WRITE_TIMEOUT`, `HTTP_HANDLER_TIMEOUT`, `HTTP_IDLE_TIMEOUT`, `STARTUP_TIMEOUT`, `SHUTDOWN_TIMEOUT`, `OUTBOUND_BREAKER_RESET`, `POSTGRES_CONNECTION_MAX_LIFETIME` |
| 100ms | `OUTBOUND_TIMEOUT`, `RABBITMQ_PUBLISH_TIMEOUT`, `RABBITMQ_RECONNECT_BASE_DELAY` |
| 10ms | `OUTBOUND_RETRY_BASE_DELAY`, `REDIS_DIAL_TIMEOUT`, `REDIS_READ_TIMEOUT`, `REDIS_WRITE_TIMEOUT` |
| 0s | `SHUTDOWN_DRAIN_DELAY` — the one that may be zero |

`RABBITMQ_RECONNECT_MAX_DELAY` has no lower bound of its own; it only has to be at least `RABBITMQ_RECONNECT_BASE_DELAY`.

Some values are checked for shape rather than size:

| Variable | Shape |
| --- | --- |
| `PORT`, `ADMIN_PORT`, `POSTGRES_PORT`, `REDIS_PORT`, `RABBITMQ_PORT` | numeric |
| `AUTH_JWKS_URL`, `TRACING_ENDPOINT` | a URL with an `http` or `https` scheme, checked only when the value is set |
| `TRUSTED_PROXIES` | a list of CIDRs; `0.0.0.0/0` and `::/0` are rejected |

Leave `TRUSTED_PROXIES` empty when nothing proxies in front.

Secret fields use `config.Secret`: `String()`, `GoString()`, and `MarshalJSON()` all return `[REDACTED]`, so they never leak through `%v` or a JSON dump. Call `.Reveal()` when the value itself is needed. None of the credentials below carry a default.

| Variable | Redacted | Required |
| --- | --- | --- |
| `POSTGRES_USER` | no | always |
| `POSTGRES_PASSWORD` | yes | always |
| `REDIS_PASSWORD` | yes | never |
| `RABBITMQ_PASSWORD` | yes | with `RABBITMQ_ENABLED` |
| `MINIO_ACCESS_KEY` | no | with `MINIO_ENABLED` |
| `MINIO_SECRET_KEY` | yes | with `MINIO_ENABLED` |


The full variable list lives in [.env.example](.env.example). Groups: `HTTP_*`, `OUTBOUND_*`, `AUTH_*`, `RATELIMIT_*`, `STARTUP_*`, `SHUTDOWN_*`, `POSTGRES_*`, `REDIS_*`, `RABBITMQ_*`, `MINIO_*`, `TRACING_*`, `PPROF_*`, plus the standalone `SERVICE_NAME`, `ENV`, `LOG_LEVEL`, `PORT`, `ADMIN_PORT`, and `TRUSTED_PROXIES`.

Postgres is required: the database is dialed in `app.New`, so `POSTGRES_*` is validated on every boot.

Optional features default to off in code: `AUTH_ENABLED`, `RATELIMIT_ENABLED`, `REDIS_ENABLED`, `RABBITMQ_ENABLED`, `MINIO_ENABLED`. `.env.example` sets their flags to `true` with each group filled in.

Tracing is optional too, through values rather than a flag. `TRACING_SAMPLE_RATIO=0` stops this service from starting traces of its own; an empty `TRACING_ENDPOINT` stops it exporting the ones that arrive. The endpoint is checked for shape when set, and demanded only once the ratio is above 0.

---

## Observability

**Log.** slog, JSON in production and text in development. Every record carries `service` and `version`; `request_id`, `trace_id`, and `span_id` follow when the context holds them. That correlation is installed by the handler, not carried by a logger passed from hand to hand — a call that takes a context (`slog.InfoContext(ctx, ...)`) is correlated from any layer, while `slog.Info(...)` without one loses all three ids and says nothing about it.

The access line from `Logger()` uses the message `request`, with `method`, `path`, `status`, `latency`, and `ip`; `sub` and `query` join when they are set. When a handler runs out of time the recorded `status` is forced to 504 — the handler has been abandoned, so whatever status it managed to write no longer matches what the client received. The level is warn for 5xx and info for everything else. The `error` line for a 5xx is written once, by `response.Error`, cause included. One failed request therefore produces exactly one error line, not two.

**Trace.** OTLP/HTTP to `TRACING_ENDPOINT` when one is set (path `/v1/traces`), sampled by `ParentBased(TraceIDRatioBased(TRACING_SAMPLE_RATIO))`, propagated as W3C `traceparent` plus baggage. With no endpoint the `TracerProvider` is built without an exporter and everything else stays: the same sampler decides, the same propagator injects, and the spans that are recorded are discarded at `End` instead of shipped. Instrumentation sits on inbound HTTP (otelgin, with `/swagger` filtered out), GORM (otelgorm), Redis (redisotel), outbound HTTP (otelhttp — the MinIO client included), and RabbitMQ, where the trace headers are injected on publish and extracted on consume, so one trace spans the broker.

The exporter is wrapped in a counter: `tracing_spans_exported_total{result}` separates the spans that were shipped from the ones that were refused. An export failure also surfaces as a warn line named `otel`, but a log line cannot be fed to `rate()` and carries no ok:error ratio — the "collector is down" alert in `prometheusrule.yaml` rests on the metric, not on the log. A second counter sits in front of it: `tracing_span_recorded_total` counts every span the SDK finishes recording, at `OnEnd`, before the batch queue. The distance between the two is where the `BatchSpanProcessor` discarded spans on *queue overflow*. A span the sampler drops never reaches `OnEnd` at all, so at `TRACING_SAMPLE_RATIO=0` with no sampled parent both counters read 0 rather than a small number.

**Metrics.** A private registry — not `prometheus.DefaultRegisterer` — plus the Go and process collectors, exposed on the admin port:

| Metric | Labels | Meaning |
| --- | --- | --- |
| `http_request_duration_seconds` | `method`, `path`, `status` | latency histogram for public requests |
| `http_requests_in_flight` | — | requests currently being served |
| `ratelimit_decisions_total` | `result`: allow, deny, error, canceled, skipped | limiter decisions |
| `ratelimit_degraded` | — | 1 while the limiter is failing open |
| `tracing_span_recorded_total` | — | spans the SDK finished recording, before the exporter |
| `tracing_spans_exported_total` | `result`: ok, error | spans shipped versus refused |
| `app_feature_enabled` | `feature`: redis, rabbitmq, minio, auth, ratelimit, tracing | 1 when the feature is wired into this pod |
| `messaging_published_total` | `result`: published, nacked, unroutable, failed | publish outcome |
| `messaging_consumed_total` | `result`: handled, unhandled, rejected | consume outcome |

The `path` label carries the Gin route template, and a request that matches no route is recorded as `unmatched`, so a scan of random URLs cannot blow up cardinality. A request that runs out of time is recorded as 504 here too, matching the access line. Metrics labelled `result` and `feature` are pre-registered at 0 so `rate()` is not blind in the first minutes; the HTTP histogram is not, since a `method`/`path`/`status` combination is only born with the first request that matches it.

`app_feature_enabled` answers the question that keeps coming up mid-incident: is this feature really live in that pod, or is the config wrong? `deploy/prometheusrule.yaml` already carries alerts over these metrics — a dead feature (`AuthDisabled`, `RateLimitDisabled`, `RedisDisabled`, `RabbitMQDisabled`, `MinioDisabled`), a limiter failing open, a limiter erroring, a limiter counting nothing while enabled, a pod serving traffic with no collector configured, failing span export, failing publishes, unroutable publishes, and a consumer that keeps dead-lettering.

**pprof.** Always on the admin port. `PPROF_BLOCK_PROFILE_RATE` and `PPROF_MUTEX_PROFILE_FRACTION` default to 0 — off — because both cost runtime. They are applied once at boot, so turning one on means changing the env and restarting the pod rather than flipping a switch on a live process; set it back to 0 once the investigation is over.

Note: `/debug/pprof/profile` and `/debug/pprof/trace` run for 30 seconds by default while `HTTP_WRITE_TIMEOUT` is 20 — the admin server is built from the same `HttpConfig` as the public one, with no env group of its own. Ask for a shorter run:

```sh
curl -o cpu.pprof 'localhost:4040/debug/pprof/profile?seconds=15'
```

The index lives at `/debug/pprof/` with the trailing slash; without it Gin answers with a redirect, and `curl -o` saves that redirect body instead of the profile.

---

## Messaging (optional)

Active when `RABBITMQ_ENABLED=true`.

**Connection.** `messaging.Conn` runs a supervisor of its own that outlives the boot context: when the connection drops it redials with a backoff from `RABBITMQ_RECONNECT_BASE_DELAY` to `RABBITMQ_RECONNECT_MAX_DELAY` — jittered between half and full so pods do not redial in lockstep — and declares the topology again; each dial attempt is capped at 15 seconds. After the first start a broker failure does not kill the process; `/health/ready` reports it instead. The first dial is different: if it fails, the boot stops there.

**Topology** is declared on connect: a topic exchange with the main queue bound to `#`, plus the dead letter pair `<exchange>.dlq` / `<queue>.dlq` on a fanout exchange. Binding `#` means the broker delivers every routing key into that one queue — the filtering happens in the handler map, not in the broker, and that is where the `unhandled` path comes from.

**Publish** uses publisher confirms and listens for `Return` — a message that cannot be routed counts as a failure (`unroutable`), not a silent success. Timeout per publish: `RABBITMQ_PUBLISH_TIMEOUT`.

**Consume** only comes alive once a handler is registered: the consumer is built only when `messageHandlers()` in `internal/app/modules.go` is not empty — while that map stays empty the publisher still runs, but nothing listens to the queue. Registering one is covered in [Adding a module](#adding-a-module). The consumer uses prefetch `RABBITMQ_PREFETCH`; every message runs under a 30 second handler timeout — a constant in `internal/messaging`, not an env var — and a consumer span that joins the publisher's trace.

Two paths lead to the DLQ, both nacked without requeue: the handler returns an error (`rejected`), or the routing key has no registered handler (`unhandled`). There is no endless retry loop, and stray messages do not pile up in the queue unnoticed.

On shutdown the consumer is stopped first, before the drain delay, so messages already in flight finish before the connection closes.

---

## Outbound client

`httpclient.New(cfg.Outbound, baseURL)` assembles an `http.Client` from a chain of transports, outermost first:

```
retry (OUTBOUND_MAX_ATTEMPTS; OUTBOUND_TIMEOUT per attempt, backoff OUTBOUND_RETRY_BASE_DELAY)
  └─ circuit breaker (OUTBOUND_BREAKER_FAILURES, reset OUTBOUND_BREAKER_RESET)
       └─ X-Request-Id propagation
            └─ otelhttp
```

- Redirects are not followed (`ErrUseLastResponse`), and every status ≥ 300 is treated as an error — a 3xx comes back as `INTERNAL`, while its status and `Location` header stay readable through `Result`.
- The response body is capped at 4 MiB; the error body read for the message is capped at 4 KiB.
- Retries are limited to idempotent methods — GET, HEAD, PUT, DELETE, OPTIONS; POST is never repeated. The statuses that trigger one: 408, 429, 500, 502, 503, 504.
- The mapping to error codes is wider than that: 408, 429, and every status ≥ 500 become `UNAVAILABLE`, the rest `INTERNAL` — both with `ResponseError` as the cause. So 501 maps to `UNAVAILABLE` yet is never retried.
- Exponential backoff, jittered between half and full; when the response carries `Retry-After` (seconds or an HTTP-date) that value wins, capped at 30 seconds.
- The breaker opens after `OUTBOUND_BREAKER_FAILURES` consecutive failures; after `OUTBOUND_BREAKER_RESET` it moves to half-open and closes only when the next attempt succeeds. A transient status counts as a breaker failure even though the response is still handed back to the caller, and no retry runs while the breaker is open.
- `X-Request-Id` is forwarded only when the request context carries one — a call made outside the request cycle leaves without it.
- A context deadline maps to `DEADLINE_EXCEEDED`, a cancellation to `CANCELED`.

Because config validates the outbound budget, retries × timeout can never outrun `HTTP_HANDLER_TIMEOUT`. A second guard runs at runtime: the next attempt is skipped when the remaining deadline cannot hold one full timeout plus its delay.

---

## Lifecycle

### Startup

```
config.Load
  └─ logging.Setup
      └─ signal.NotifyContext           SIGINT, SIGTERM
          └─ app.New                    bounded by STARTUP_TIMEOUT
              ├─ gin.SetMode
              ├─ bind.Setup
              ├─ metrics.New
              ├─ tracing.Setup          registered first → flushed last
              ├─ connect                Postgres, Redis, RabbitMQ, MinIO
              ├─ buildModules           health, auth, ratelimit, publisher, consumer
              ├─ router.New / NewAdmin
              ├─ newServer ×2
              └─ listen                 registered last → closed first
                  └─ app.Run            consumer.Start, then serve admin + public
```

### Shutdown

`SIGINT` or `SIGTERM` starts the following sequence, bounded by `SHUTDOWN_TIMEOUT`:

1. `health.Drain()` — `/health/ready` starts answering `503 draining` at once
2. the RabbitMQ consumer stops and waits for its in-flight handlers
3. wait out `SHUTDOWN_DRAIN_DELAY`, the pause that lets the load balancer take the pod out of rotation before the listeners close
4. `Shutdown` on the public server, then on the admin server
5. every closer runs in **reverse** registration order: admin listener, public listener, publisher, auth, rabbit, redis, postgres, and the tracing flush last, so the spans from the earlier steps still leave the process

The tracing flush is the one exception to that budget: its closer opens a fresh context with the full `SHUTDOWN_TIMEOUT`, so the last spans are not lost merely because the shutdown clock has run out. The theoretical worst case approaches twice `SHUTDOWN_TIMEOUT`.

MinIO has no closer: the client is stateless, with no pool to release.

In Kubernetes, `terminationGracePeriodSeconds: 45` has to exceed `SHUTDOWN_TIMEOUT` (30s). Locally, `make image-stop` uses `docker stop -t 35`.

---

## Migrations

The SQL files live in `migrations/` and are embedded into the binary with `go:embed`. There are two ways to run them:

```sh
make migrate-up                 # golang-migrate CLI, for local work
./server migrate                # binary subcommand, used by the init container
```

Both apply the same migrations, but they read them from different places: the CLI from the files in `migrations/`, the binary from the copy embedded at build time. A new `.sql` file is therefore invisible to `./server migrate` until the binary is rebuilt, and an init container only applies what existed when its image was built. `./server migrate` loads the same config as the server, so the init container in `deploy/deployment.yaml` reuses an identical `envFrom` — there is no second DSN to drift out of step. That DSN is rewritten to the `pgx5://` scheme so golang-migrate drives the database through the same pgx driver as the application.

Create a new migration:

```sh
make migrate-create name=create_users_table
```

`migrations/000001_create_xxx_table.*` is a placeholder; delete it when the first module lands.

---

## Deploy

The manifests in `deploy/`: `deployment.yaml`, `service.yaml`, `ingress.yaml`, `configmap.yaml.example`, `secret.yaml.example`, `pdb.yaml`, `podmonitor.yaml`, `prometheusrule.yaml`.

`configmap.yaml` and `secret.yaml` are **not** tracked in git. Copy them from the `.example` files:

```sh
cp deploy/configmap.yaml.example deploy/configmap.yaml
cp deploy/secret.yaml.example deploy/secret.yaml
# fill the <...> placeholders: database host, JWKS, ingress CIDR, credentials
```

An empty line in the ConfigMap is not the same as "not set". For a key that has a default, viper ignores the empty environment variable and the default still applies; for a required key without one — `POSTGRES_USER`, `POSTGRES_PASSWORD`, or a group field whose flag is `true` — validation fails. For a feature that is switched off, the line may be deleted or left empty: `excludedunlesson` only asks for a zero value, and both satisfy it. A local `.env` behaves differently, since an empty value there comes from the config file, and the file outranks the default.

The `Service` is a ClusterIP on port `4041`; what faces the outside is `ingress.yaml` (`ingressClassName: nginx`, no `host`, so it matches any). That Ingress also holds the per-IP rate limit through nginx annotations — `limit-rps: 50`, `limit-burst-multiplier: 3`, `limit-connections: 20` — the counterpart to the per-subject limiter inside the application ([Rate limit](#rate-limit)).

`kind.yaml` maps the node's `80` and `443` to `4041` and `4443` on the host, and labels the node `ingress-ready=true`, which is what the ingress-nginx controller looks for. The node image is pinned to `kindest/node:v1.36.1` with its digest, and the cluster is named `gin-boilerplate` — the same value as `CLUSTER` in `make/k8s.mk`, so the context is always `kind-gin-boilerplate`.

A local cluster — `kind` comes from `go install`, `kubectl` ships with Docker Desktop:

```sh
go install sigs.k8s.io/kind@v0.32.0
make cluster-up     # create the cluster, install ingress-nginx, wait for it
make cluster-down   # tear it down
```

kind does not ship the ingress-nginx controller, so `cluster-up` installs it through `ingress-install` — the version is pinned in `make/k8s.mk` as `INGRESS_NGINX_VERSION`.

Pairing `controller-v1.15.1` with node image 1.36.1 falls outside the upstream support matrix — the reason is in [Known limitations](#known-limitations). If the controller misbehaves, create the cluster on a node image it still supports:

```sh
kind create cluster --name gin-boilerplate --config kind.yaml --image kindest/node:v1.35.5
make ingress-install
```

Pull credentials for GHCR — the image is private unless you change that:

```sh
kubectl create secret docker-registry ghcr \
  --docker-server=ghcr.io \
  --docker-username=<user> \
  --docker-password=<token-with-read:packages>
```

Apply:

```sh
kubectl apply -f deploy/configmap.yaml -f deploy/secret.yaml
kubectl apply -f deploy/
kubectl rollout status deploy/gin-boilerplate
```

Verify:

```sh
kubectl logs deploy/gin-boilerplate -c migrate      # "schema migrated" or "schema already up to date"
kubectl port-forward deploy/gin-boilerplate 4040:4040
curl -s localhost:4040/health/ready | jq
```

Rollback:

```sh
kubectl rollout undo deploy/gin-boilerplate
```

Migrations do not roll back with the Deployment. Write them backward compatible — add a nullable column first, drop it a release later — if a rollback has to stay safe.

`make manifests` validates them — kubeconform in strict mode against the Kubernetes 1.36.1 schemas plus the CRD catalog for PodMonitor and PrometheusRule — and CI runs it too. The `*.yaml.example` files are piped in through stdin because kubeconform selects files by extension; without that, a schema mistake in a template would only surface at `kubectl apply`.

---

## Image release

The `image.yml` workflow runs on `v*` tags, on every pull request (build and smoke test only, no push), and on demand through `workflow_dispatch`:

1. tags only: the `Latest release:` line in this README is matched against the tag being pushed, and the release stops if they differ — prerelease tags (`v*-*`) are skipped. That line is part of the pipeline, not a note
2. build `linux/amd64`, run it briefly, and confirm the binary reports the same version as the tag — the version is injected through `-ldflags -X main.version`, so a tag that does not line up is caught here
3. tags only: build `linux/amd64,linux/arm64` and push to `ghcr.io/<repo>`

The tags it produces: `{{version}}`, `{{major}}.{{minor}}`, `pr-<n>`, and `sha-...`.

What the [Dockerfile](Dockerfile) provides: `alpine:3.24` with `ca-certificates`, the non-root user `10001`, a static binary (`CGO_ENABLED=0`, `-trimpath`, `-s -w`), and `EXPOSE` on 4041 and 4040. A read-only root filesystem, all capabilities dropped, and `/tmp` as the only writable path are not properties of the image — they come from the `securityContext` and the `emptyDir` volume in `deploy/deployment.yaml`, so a plain `docker run` does not apply them.

---

## CI

| Workflow | When | What it runs |
| --- | --- | --- |
| `ci.yml` (job `ci`) | push to main, pull requests | `make check`, `make test-race`, golangci-lint-action, `make docs-check`, `make manifests`, docker build (no push) |
| `ci.yml` (job `integration`) | push to main, pull requests | `make test-integration` — real Postgres, Redis, MinIO, and RabbitMQ through Testcontainers |
| `image.yml` | `v*` tags, pull requests, manual | multi-arch build, version smoke test, push to GHCR (tags only) |
| `security.yml` | Mondays 02:00 UTC, pull requests, manual | `govulncheck ./...`, pinned to `govulncheck@v1.6.0` |

`make ci` runs `check` → `test-race` → `lint` → `manifests` → `docs-check`. CI runs the same checks with three differences: lint goes through `golangci-lint-action` instead of `make lint`, `docs-check` and `manifests` swap places, and CI then builds the image without pushing — a step `make ci` does not have.

`docs-check` regenerates with `swag init` and then runs `git diff --exit-code docs/`, so it fails whenever `docs/` differs from what the annotations produce — the OpenAPI document always comes from the annotations and is never hand-edited.

`dependabot.yml` bumps three ecosystems weekly: `gomod`, `github-actions`, and `docker` (the base images in the `Dockerfile`). Everything else is manual, because it is not a manifest Dependabot can read: tool versions written inside a `run:` step (`swag`, `kubeconform`, `govulncheck`), the `version:` input of `golangci-lint-action`, the node image in `kind.yaml`, `INGRESS_NGINX_VERSION` in `make/k8s.mk`, and the `go install` list in [Prerequisites](#prerequisites).

---

## Known limitations

- *Constructor injection* wired without a container. In the *composition root*, `internal/app/modules.go`, modules are registered by hand as `router.Registrar` and `messaging.Handler` values — *self-registration* through `init()` comes too early: *package initialization* runs before `main`, so a registry would be built before anything is dialed. An unregistered module still compiles, but its routes never exist.
- *Fail-fast* startup. Connections are dialed in `app.New` — Postgres unconditionally, Redis, RabbitMQ, and MinIO only when their `*_ENABLED` flag is on — and a failed dial stops the startup. That is deliberate: a pod that cannot reach what it needs never enters *rotation*, and a wrong host or credential surfaces at start instead of on the first request. The same outage later only turns the pod `NotReady` until the dependency recovers.
- *Fail-open* rate limiting by default. `RATELIMIT_FAIL_MODE` carries no default — it is required whenever the limiter is on — and both `.env.example` and `deploy/configmap.yaml.example` ship `open`. The trade is *graceful degradation*: an outage in Redis should not reach the API, and *edge* rate limiting keeps running *per-IP* at the ingress (`deploy/ingress.yaml`). Under `open` one subject can issue unbounded requests while Redis is unavailable, and the `ratelimit_degraded` gauge is the only signal; under `closed` the warning is still written once per transition, but `response.Error` logs every 5xx, so the same outage costs one error line per rejected request.
- Tracing is optional; the tracer provider is not. `tracing.Setup` registers a global `TracerProvider`, the sampler, and the W3C propagator whatever the configuration, and adds the OTLP exporter only when `TRACING_ENDPOINT` carries a value — *head-based sampling* stays the only setting, so at `TRACING_SAMPLE_RATIO=0` the sampler drops every trace this service starts while `ParentBased` still records one that arrives with the *sampled* flag set. Keeping the sampler and the propagator outside that branch is deliberate: a Drop decision clears the *sampled* flag on the way out, so a service that stopped sampling in order to stop exporting would silence every service behind it as well. The price is a service that exports nothing and still records what is handed to it — spans built and discarded, a gap where its work belongs in a trace that continues on both sides of it.
- Span drops are inferred, not counted. `tracing_span_recorded_total` counts at `OnEnd` and `tracing_spans_exported_total` at the exporter, so the spans `BatchSpanProcessor` discards on *queue overflow* appear as the gap between them. The SDK keeps that loss in an internal counter and exposes no seam to read it, which is why the number is a subtraction rather than a metric. A batch still in flight moves the two apart on its own, so the gap means loss only when it persists — an exact figure would need the SDK's experimental self-observability (`OTEL_GO_X_OBSERVABILITY`), and with it an OTel `MeterProvider` this service does not have.
- Retired ingress controller. `make cluster-up` installs `controller-v1.15.1`, the final release: upstream declared *retirement*, and after March 2026 there are no releases, no bugfixes, and no security patches. It stays because existing deployments keep working and the published images remain available, while moving means re-expressing the *per-IP* limits under another API. The support matrix ends at Kubernetes 1.35 while `kind.yaml` pins node image 1.36.1, so the pairing runs untested upstream; the replacement is in [TODO](#todo).
- No consumer retry. A handler that returns an error is nacked without requeue and *dead-lettered* at once, and so is a message whose routing key has no handler. That is deliberate: requeueing in place turns a *poison message* into an endless *redelivery loop* that starves the queue. A dependency that blips for a second still costs a dead letter someone has to replay by hand; staged retry is in [TODO](#todo).
- Development-only API docs. The `/` redirect and `/swagger/*any` routes are registered only when `ENV=development`, though the generated OpenAPI document is compiled into the binary either way. The trade is a smaller *attack surface*: the spec enumerates every route, parameter, and schema. Elsewhere the contract has to be read from `docs/swagger.json` or from a local run.

---

## TODO

- *Scaffolding*: generate a new service from this boilerplate.
- Staged consumer retry: *redeliver* a failed message with *backoff*, *dead-lettering* it only after the attempts run out.
- Autoscaling with HorizontalPodAutoscaler: *horizontal scaling* of the Deployment's replicas from observed metrics.
- Network isolation with NetworkPolicy: *ingress* and *egress* rules that isolate this pod from unselected traffic.
- Manifest apply in CI: prove a cluster accepts the manifests and the rollout succeeds.
- Gateway API migration: replace the retired ingress-nginx with a maintained implementation.
