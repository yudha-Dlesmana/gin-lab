# Gin Boilerplate

Boilerplate for a RESTful service in Go. This repository provides infrastructure — no business modules are included.

| Component | Role |
| --- | --- |
| Gin | HTTP framework; two separate engines — public and admin |
| Postgres | Required. Dialed at startup; the process exits if unreachable. |
| Redis, MinIO, RabbitMQ | Optional (`REDIS_ENABLED`, `MINIO_ENABLED`, `RABBITMQ_ENABLED`) |
| OpenTelemetry, Prometheus | Cross-cutting, always on; OTLP/HTTP traces, private Prometheus registry on the admin port |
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
| `internal/tracing` | trace export: sets up the OTLP/HTTP exporter and sampler, counts every span it ships |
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

When Redis fails the limiter **fails open** — the request goes through, `ratelimit_degraded` flips to 1, and the limiter logs a warning once per transition, not per request. Recovery is symmetric. A request whose context is already gone is recorded as `canceled` and passed along untouched.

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
- `RATELIMIT_ENABLED=true` requires `REDIS_ENABLED=true` — Redis stores the limiter's state
- **outbound budget** (`OUTBOUND_*`): `MAX_ATTEMPTS × TIMEOUT` plus backoff (`RETRY_BASE_DELAY`) must stay under `HTTP_HANDLER_TIMEOUT`, so retries never spend the deadline of the request they serve

The rate-limit and outbound-budget rules compare fields across structs, which a tag cannot reach. They live in `configInvariants` and name the offending env var.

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
| `AUTH_JWKS_URL`, `TRACING_ENDPOINT` | a URL with an `http` or `https` scheme |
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

Postgres and tracing are required: the database is always dialed and the exporter always installed, so `POSTGRES_*` and `TRACING_*` are validated on every boot.

Optional features default to off in code: `AUTH_ENABLED`, `RATELIMIT_ENABLED`, `REDIS_ENABLED`, `RABBITMQ_ENABLED`, `MINIO_ENABLED`. `.env.example` sets their flags to `true` with each group filled in.

---

## Observability

**Log.** slog, JSON in production and text in development. Every record carries `service` and `version`; `request_id`, `trace_id`, and `span_id` follow when the context holds them. That correlation is installed by the handler, not carried by a logger passed from hand to hand — a call that takes a context (`slog.InfoContext(ctx, ...)`) is correlated from any layer, while `slog.Info(...)` without one loses all three ids and says nothing about it.

The access line from `Logger()` uses the message `request`, with `method`, `path`, `status`, `latency`, and `ip`; `sub` and `query` join when they are set. When a handler runs out of time the recorded `status` is forced to 504 — the handler has been abandoned, so whatever status it managed to write no longer matches what the client received. The level is warn for 5xx and info for everything else. The `error` line for a 5xx is written once, by `response.Error`, cause included. One failed request therefore produces exactly one error line, not two.

**Trace.** OTLP/HTTP to `TRACING_ENDPOINT` (path `/v1/traces`), sampled by `ParentBased(TraceIDRatioBased(TRACING_SAMPLE_RATIO))`, propagated as W3C `traceparent` plus baggage. Instrumentation sits on inbound HTTP (otelgin, with `/swagger` filtered out), GORM (otelgorm), Redis (redisotel), outbound HTTP (otelhttp — the MinIO client included), and RabbitMQ, where the trace headers are injected on publish and extracted on consume, so one trace spans the broker.

The exporter is wrapped in a counter: `tracing_spans_exported_total{result}` separates the spans that were shipped from the ones that were refused. An export failure also surfaces as a warn line named `otel`, but a log line cannot be fed to `rate()` and carries no ok:error ratio — the "collector is down" alert in `prometheusrule.yaml` rests on the metric, not on the log. What it does not cover: spans dropped when the batch processor queue fills never reach the exporter, so they are never counted.

**Metrics.** A private registry — not `prometheus.DefaultRegisterer` — plus the Go and process collectors, exposed on the admin port:

| Metric | Labels | Meaning |
| --- | --- | --- |
| `http_request_duration_seconds` | `method`, `path`, `status` | latency histogram for public requests |
| `http_requests_in_flight` | — | requests currently being served |
| `ratelimit_decisions_total` | `result`: allow, deny, error, canceled, skipped | limiter decisions |
| `ratelimit_degraded` | — | 1 while the limiter is failing open |
| `tracing_spans_exported_total` | `result`: ok, error | spans shipped versus refused |
| `app_feature_enabled` | `feature`: redis, rabbitmq, minio, auth, ratelimit | 1 when the feature is wired into this pod |
| `messaging_published_total` | `result`: published, nacked, unroutable, failed | publish outcome |
| `messaging_consumed_total` | `result`: handled, unhandled, rejected | consume outcome |

The `path` label carries the Gin route template, and a request that matches no route is recorded as `unmatched`, so a scan of random URLs cannot blow up cardinality. A request that runs out of time is recorded as 504 here too, matching the access line. Metrics labelled `result` and `feature` are pre-registered at 0 so `rate()` is not blind in the first minutes; the HTTP histogram is not, since a `method`/`path`/`status` combination is only born with the first request that matches it.

`app_feature_enabled` answers the question that keeps coming up mid-incident: is this feature really live in that pod, or is the config wrong? `deploy/prometheusrule.yaml` already carries alerts over these metrics — a dead feature (`AuthDisabled`, `RateLimitDisabled`, `RedisDisabled`, `RabbitMQDisabled`, `MinioDisabled`), a limiter failing open, a limiter erroring, a limiter counting nothing while enabled, failing span export, failing publishes, unroutable publishes, and a consumer that keeps dead-lettering.

**pprof.** Always on the admin port. `PPROF_BLOCK_PROFILE_RATE` and `PPROF_MUTEX_PROFILE_FRACTION` default to 0 — off — because both cost runtime. They are applied once at boot, so turning one on means changing the env and restarting the pod rather than flipping a switch on a live process; set it back to 0 once the investigation is over.

Note: `/debug/pprof/profile` and `/debug/pprof/trace` run for 30 seconds by default while `HTTP_WRITE_TIMEOUT` is 20 — the admin server is built from the same `HttpConfig` as the public one, with no env group of its own. Ask for a shorter run:

```sh
curl -o cpu.pprof 'localhost:4040/debug/pprof/profile?seconds=15'
```

The index lives at `/debug/pprof/` with the trailing slash; without it Gin answers with a redirect, and `curl -o` saves that redirect body instead of the profile.

---

## Messaging (opsional)

Aktif kalau `RABBITMQ_ENABLED=true`.

**Koneksi.** `messaging.Conn` punya supervisor sendiri yang hidup lebih lama dari context boot: kalau koneksi putus, ia redial dengan backoff `RABBITMQ_RECONNECT_BASE_DELAY` → `RABBITMQ_RECONNECT_MAX_DELAY` — ber-jitter setengah sampai penuh, supaya pod tidak redial serempak — lalu mendeklarasikan ulang topologi; tiap percobaan dial dibatasi 15 detik. Setelah start pertama, kegagalan broker tidak mematikan proses; `/health/ready` yang melaporkannya. Dial pertama beda: kalau gagal, boot berhenti di situ.

**Topologi** dideklarasikan saat connect: exchange utama bertipe topic dengan queue utama di-bind `#`, plus dead letter `<exchange>.dlq` / `<queue>.dlq` bertipe fanout. Bind `#` berarti broker mengirim semua routing key ke satu queue — penyaringan terjadi di map handler, bukan di broker, dan dari situlah jalur `unhandled` berasal.

**Publish** memakai publisher confirm dan mendengarkan `Return` — pesan yang tidak routable dihitung sebagai kegagalan (`unroutable`), bukan sukses diam-diam. Timeout per publish: `RABBITMQ_PUBLISH_TIMEOUT`.

**Consume** baru hidup setelah ada handler terdaftar: consumer hanya dibuat kalau `messageHandlers()` di `internal/app/modules.go` tidak kosong — selama map itu kosong publisher tetap jalan, tapi tidak ada yang menyimak queue. Cara mendaftarkannya ada di [Adding a module](#adding-a-module). Consumer memakai prefetch `RABBITMQ_PREFETCH`; setiap pesan dijalankan dengan timeout handler 30 detik — konstanta di `internal/messaging`, bukan env — dan span consumer yang menyambung ke trace milik publisher.

Dua jalan menuju DLQ, keduanya nack tanpa requeue: handler mengembalikan error (`rejected`), atau routing key tidak punya handler terdaftar (`unhandled`). Tidak ada retry loop tak berujung, dan pesan asing tidak menumpuk diam-diam di queue.

Saat shutdown, consumer dihentikan lebih dulu (sebelum drain delay) supaya pesan yang sedang diproses selesai sebelum koneksi ditutup.

---

## Outbound client

`httpclient.New(cfg.Outbound, baseURL)` merakit `http.Client` dengan rantai transport, dari luar ke dalam:

```
retry (OUTBOUND_MAX_ATTEMPTS; OUTBOUND_TIMEOUT per percobaan, backoff OUTBOUND_RETRY_BASE_DELAY)
  └─ circuit breaker (OUTBOUND_BREAKER_FAILURES, reset OUTBOUND_BREAKER_RESET)
       └─ propagasi X-Request-Id
            └─ otelhttp
```

- Redirect tidak diikuti (`ErrUseLastResponse`), dan semua status ≥ 300 diperlakukan sebagai error — 3xx keluar sebagai `INTERNAL`, sementara status dan header `Location`-nya tetap terbaca lewat `Result`.
- Body respons dibatasi 4 MiB; body error yang dibaca untuk pesan dibatasi 4 KiB.
- Retry hanya untuk metode idempotent — GET, HEAD, PUT, DELETE, OPTIONS; POST tidak pernah diulang. Status yang memicu retry: 408, 429, 500, 502, 503, 504.
- Pemetaan ke kode error lebih luas dari itu: 408, 429, dan semua status ≥ 500 jadi `UNAVAILABLE`, sisanya `INTERNAL` — keduanya dengan `ResponseError` sebagai cause. Jadi 501 dipetakan `UNAVAILABLE` tapi tidak pernah di-retry.
- Backoff eksponensial ber-jitter setengah sampai penuh; kalau respons membawa `Retry-After` (detik atau HTTP-date), nilainya yang dipakai, dibatasi 30 detik.
- Breaker terbuka setelah `OUTBOUND_BREAKER_FAILURES` kegagalan beruntun; setelah `OUTBOUND_BREAKER_RESET` ia masuk half-open dan baru menutup kalau percobaan berikutnya berhasil. Status transient dihitung sebagai kegagalan breaker meski responsnya tetap diteruskan ke pemanggil, dan selama breaker terbuka retry tidak dilakukan.
- `X-Request-Id` diteruskan hanya kalau ada di context request — panggilan dari luar siklus request berangkat tanpa header itu.
- Deadline context dipetakan ke `DEADLINE_EXCEEDED`, pembatalan ke `CANCELED`.

Karena validasi budget outbound di config, kombinasi retry × timeout tidak akan pernah melewati `HTTP_HANDLER_TIMEOUT`. Di runtime ada penjaga kedua: percobaan berikutnya dilewati kalau sisa deadline request tidak cukup untuk satu timeout penuh plus jedanya.

---

## Lifecycle

### Startup
config.Load
  └─ logging.Setup
      └─ signal.NotifyContext           SIGINT, SIGTERM
          └─ app.New                    dibatasi STARTUP_TIMEOUT
              ├─ gin.SetMode
              ├─ bind.Setup
              ├─ metrics.New
              ├─ tracing.Setup          closer pertama → flush terakhir
              ├─ connect                Postgres, Redis, RabbitMQ, MinIO
              ├─ buildModules           health, auth, ratelimit, publisher, consumer
              ├─ router.New / NewAdmin
              ├─ newServer ×2
              └─ listen                 closer terakhir → ditutup pertama
                  └─ app.Run            consumer.Start, serve admin + public

### Shutdown

`SIGINT`/`SIGTERM` memulai urutan berikut, dibatasi `SHUTDOWN_TIMEOUT`:

1. `health.Drain()` — `/health/ready` langsung membalas `503 draining`
2. consumer RabbitMQ dihentikan dan menunggu handler in-flight
3. tunggu `SHUTDOWN_DRAIN_DELAY` — jeda supaya load balancer sempat mencabut pod dari rotasi sebelum listener ditutup
4. `Shutdown` server publik lalu server admin
5. semua closer dijalankan **terbalik** dari urutan pendaftaran, jadi eksekusinya: listener admin, listener publik, publisher, auth, rabbit, redis, postgres, dan flush tracing paling akhir — supaya span dari langkah-langkah shutdown sebelumnya masih terkirim

Flush tracing adalah pengecualian dari budget di atas: closernya membuat context baru dengan `SHUTDOWN_TIMEOUT` penuh, supaya span terakhir tidak hilang cuma karena sisa waktu shutdown sudah habis. Worst case teoretis jadi mendekati dua kali `SHUTDOWN_TIMEOUT`.

MinIO tidak punya closer: kliennya stateless, tidak ada pool yang perlu ditutup.

Di Kubernetes, `terminationGracePeriodSeconds: 45` harus lebih besar dari `SHUTDOWN_TIMEOUT` (30s). Untuk container lokal, `make image-stop` memakai `docker stop -t 35`.

---

## Migrations

File SQL ada di `migrations/` dan di-embed ke binary lewat `go:embed`. Ada dua cara menjalankannya:

```sh
make migrate-up                 # CLI golang-migrate, untuk lokal
./server migrate                # subcommand binary, dipakai init container
```

Keduanya menjalankan isi yang sama, tapi dari sumber berbeda: CLI membaca file di `migrations/`, binary membaca salinan yang sudah di-embed saat build. Jadi file `.sql` baru belum terlihat oleh `./server migrate` sampai binary di-build ulang, dan init container hanya menjalankan migrasi yang ada saat image itu dibuat. `./server migrate` memakai config yang sama dengan server, jadi init container di `deploy/deployment.yaml` cukup memakai `envFrom` yang identik — tidak ada DSN kedua yang bisa melenceng. DSN-nya di-rewrite ke skema `pgx5://` supaya golang-migrate memakai driver pgx yang sama dengan aplikasi.

Buat migrasi baru:

```sh
make migrate-create name=create_users_table
```

`migrations/000001_create_xxx_table.*` adalah placeholder; hapus saat modul pertama masuk.

---

## Deploy

Manifest di `deploy/`: `deployment.yaml`, `service.yaml`, `ingress.yaml`, `configmap.yaml.example`, `secret.yaml.example`, `pdb.yaml`, `podmonitor.yaml`, `prometheusrule.yaml`.

`configmap.yaml` dan `secret.yaml` **tidak** dilacak git. Salin dari file `.example`:

```sh
cp deploy/configmap.yaml.example deploy/configmap.yaml
cp deploy/secret.yaml.example deploy/secret.yaml
# isi placeholder <...>: host DB, JWKS, CIDR ingress, kredensial
```

Baris kosong di ConfigMap bukan "tidak diset": untuk key yang punya default, viper mengabaikan env var kosong dan default tetap dipakai; untuk key wajib tanpa default (`POSTGRES_USER`, `POSTGRES_PASSWORD`, atau field grup yang flagnya `true`) hasilnya validasi gagal. Untuk fitur yang dimatikan, barisnya boleh dihapus atau dikosongkan — `excludedunlesson` menuntut nilainya kosong, dan keduanya memenuhi itu. Berbeda dengan `.env` lokal: di sana nilai kosong berasal dari file, dan file menang atas default.

`Service` bertipe ClusterIP di port `4041`; yang menghadap keluar adalah `ingress.yaml` (`ingressClassName: nginx`, tanpa `host`, jadi cocok untuk host apa pun). Ingress itu juga yang memegang rate limit per-IP lewat anotasi nginx — `limit-rps: 50`, `limit-burst-multiplier: 3`, `limit-connections: 20` — pasangan dari limiter per-subject di aplikasi ([Rate limit](#rate-limit)).

`kind.yaml` memetakan port `80` dan `443` node ke `4041` dan `4443` di host, dan memberi node label `ingress-ready=true` yang dicari controller ingress-nginx. Node image-nya dipin ke `kindest/node:v1.36.1` beserta digest, dan nama clusternya `gin-boilerplate` — sama dengan `CLUSTER` di `make/k8s.mk`, jadi context yang dipakai selalu `kind-gin-boilerplate`.

Cluster lokal — `kind` dipasang lewat `go install`, `kubectl` ikut Docker Desktop:

```sh
go install sigs.k8s.io/kind@v0.32.0
make cluster-up     # buat cluster, pasang ingress-nginx, tunggu sampai siap
make cluster-down   # hapus lagi
```

Controller ingress-nginx tidak ikut kind, jadi `cluster-up` memasangnya sendiri lewat `ingress-install` — versinya dipin di `make/k8s.mk` (`INGRESS_NGINX_VERSION`).

Kombinasi `controller-v1.15.1` dengan node image 1.36.1 berada di luar matriks dukungan upstream — alasannya di [Known limitations](#known-limitations). Kalau controller bermasalah, buat cluster dengan node image yang masih didukung:

```sh
kind create cluster --name gin-boilerplate --config kind.yaml --image kindest/node:v1.35.5
make ingress-install
```

Kredensial pull GHCR (image-nya privat kecuali kamu mengubahnya):

```sh
kubectl create secret docker-registry ghcr \
  --docker-server=ghcr.io \
  --docker-username=<user> \
  --docker-password=<token-dengan-read:packages>
```

Apply:

```sh
kubectl apply -f deploy/configmap.yaml -f deploy/secret.yaml
kubectl apply -f deploy/
kubectl rollout status deploy/gin-boilerplate
```

Verifikasi:

```sh
kubectl logs deploy/gin-boilerplate -c migrate      # "schema migrated" atau "schema already up to date"
kubectl port-forward deploy/gin-boilerplate 4040:4040
curl -s localhost:4040/health/ready | jq
```

Rollback:

```sh
kubectl rollout undo deploy/gin-boilerplate
```

Migrasi tidak ikut di-rollback. Tulis migrasi yang kompatibel mundur (tambah kolom nullable dulu, hapus di rilis berikutnya) kalau rollback harus aman.

Manifest divalidasi `make manifests` (kubeconform, strict, skema Kubernetes 1.36.1 + katalog CRD untuk PodMonitor/PrometheusRule) dan ikut dijalankan di CI. Berkas `*.yaml.example` disuapkan lewat stdin karena kubeconform memilih file berdasarkan ekstensi — tanpa itu, salah skema di template baru terasa setelah `kubectl apply`.

---

## Rilis image

Workflow `image.yml` berjalan pada tag `v*`, di setiap PR (build + smoke test saja, tanpa push), dan bisa dipicu manual lewat `workflow_dispatch`:

1. hanya pada tag: baris `Latest release:` di README dicocokkan dengan tag yang dipush, dan rilis berhenti kalau keduanya berbeda — tag prerelease (`v*-*`) dilewati. Baris itu bagian dari pipeline, bukan catatan
2. build `linux/amd64`, jalankan sebentar, dan pastikan binary melaporkan versi yang sama dengan tag — versi disuntik lewat `-ldflags -X main.version`, jadi tag yang tidak nyambung akan tertangkap di sini
3. hanya pada tag: build `linux/amd64,linux/arm64` dan push ke `ghcr.io/<repo>`

Tag yang dihasilkan: `{{version}}`, `{{major}}.{{minor}}`, `pr-<n>`, dan `sha-...`.

Yang datang dari [Dockerfile](Dockerfile): `alpine:3.24` plus `ca-certificates`, user non-root `10001`, binary statis (`CGO_ENABLED=0`, `-trimpath`, `-s -w`), port 4041 dan 4040 di-`EXPOSE`. Root filesystem read-only, capability di-drop semua, dan `/tmp` sebagai satu-satunya yang writable bukan properti image — ketiganya dipasang `securityContext` dan volume `emptyDir` di `deploy/deployment.yaml`, jadi `docker run` biasa tidak menerapkannya.

---

## CI

| Workflow | Kapan | Isi |
| --- | --- | --- |
| `ci.yml` (job `ci`) | push ke main, PR | `make check`, `make test-race`, golangci-lint-action, `make docs-check`, `make manifests`, docker build (tanpa push) |
| `ci.yml` (job `integration`) | push ke main, PR | `make test-integration` — testcontainers Postgres/Redis/MinIO/RabbitMQ asli |
| `image.yml` | tag `v*`, PR, manual | build multi-arch + smoke test versi + push GHCR (hanya pada tag) |
| `security.yml` | Senin 02:00 UTC, PR, manual | `govulncheck ./...`, dipin ke `govulncheck@v1.6.0` |

`make ci` menjalankan `check` → `test-race` → `lint` → `manifests` → `docs-check`. CI menjalankan pemeriksaan yang sama dengan tiga beda: lint lewat `golangci-lint-action` alih-alih `make lint`, `docs-check` dan `manifests` bertukar urutan, dan setelah itu CI masih membangun image (tanpa push) — langkah yang tidak ada di `make ci`.

`docs-check` menjalankan ulang `swag init` lalu `git diff --exit-code docs/`, jadi gagal kalau `docs/` tidak identik dengan hasil regenerasi — spec OpenAPI selalu berasal dari anotasi, tidak pernah disunting tangan.

`dependabot.yml` menaikkan tiga ekosistem tiap minggu: `gomod`, `github-actions`, dan `docker` (base image di `Dockerfile`). Sisanya manual, karena bukan manifest yang bisa dibaca Dependabot: versi tool yang ditulis di dalam `run:` (`swag`, `kubeconform`, `govulncheck`), input `version:` milik `golangci-lint-action`, node image di `kind.yaml`, `INGRESS_NGINX_VERSION` di `make/k8s.mk`, dan daftar `go install` di [Prerequisites](#prerequisites).

---

## Known limitations

- *Constructor injection* wired without a container. In the *composition root*, `internal/app/modules.go`, modules are registered by hand as `router.Registrar` and `messaging.Handler` values — *self-registration* through `init()` comes too early: *package initialization* runs before `main`, so a registry would be built before anything is dialed. An unregistered module still compiles, but its routes never exist.
- *Fail-fast* startup. Connections are dialed in `app.New` — Postgres unconditionally, Redis, RabbitMQ, and MinIO only when their `*_ENABLED` flag is on — and a failed dial stops the startup. That is deliberate: a pod that cannot reach what it needs never enters *rotation*, and a wrong host or credential surfaces at start instead of on the first request. The same outage later only turns the pod `NotReady` until the dependency recovers.
- Tracing is always installed. `tracing.Setup` registers a global `TracerProvider` on every boot, and *head-based sampling* is the only setting: at `TRACING_SAMPLE_RATIO=0` the sampler drops every trace this service starts, while `ParentBased` still records and exports a trace that arrives with the *sampled* flag set. The trade is a single code path in development and production — broken *context propagation*, or a span that is never ended, fails the same way everywhere instead of hiding where tracing happens to be off. At ratio 0 the endpoint still carries a value — the default `http://localhost:4318` — so the config names a collector nothing will ever reach; making it optional is in [TODO](#todo).
- *Fail-open* rate limiting. When the quota check (`Limiter.Allow`) errors, the limiter logs a warning once and the request passes with no quota applied. The trade is *graceful degradation*: an outage in Redis should not reach the API, and *edge* rate limiting keeps running *per-IP* at the ingress (`deploy/ingress.yaml`). While Redis is unavailable, one subject can issue unbounded requests, and the `ratelimit_degraded` gauge is the only signal. Making the policy configurable is in [TODO](#todo).
- Span drops go uncounted. `tracing_spans_exported_total` counts what reaches the exporter, but the SDK's `BatchSpanProcessor` discards spans on *queue overflow* well before that, recording the loss only in an internal counter. The exporter was the one seam the SDK exposes, so that is where the counter went. The metric can read 100% `ok` while spans disappear upstream; counting at `OnEnd` is in [TODO](#todo).
- Retired ingress controller. `make cluster-up` installs `controller-v1.15.1`, the final release: upstream declared *retirement*, and after March 2026 there are no releases, no bugfixes, and no security patches. It stays because existing deployments keep working and the published images remain available, while moving means re-expressing the *per-IP* limits under another API. The support matrix ends at Kubernetes 1.35 while `kind.yaml` pins node image 1.36.1, so the pairing runs untested upstream; the replacement is in [TODO](#todo).
- No consumer retry. A handler that returns an error is nacked without requeue and *dead-lettered* at once, and so is a message whose routing key has no handler. That is deliberate: requeueing in place turns a *poison message* into an endless *redelivery loop* that starves the queue. A dependency that blips for a second still costs a dead letter someone has to replay by hand; staged retry is in [TODO](#todo).
- Development-only API docs. The `/` redirect and `/swagger/*any` routes are registered only when `ENV=development`, though the generated OpenAPI document is compiled into the binary either way. The trade is a smaller *attack surface*: the spec enumerates every route, parameter, and schema. Elsewhere the contract has to be read from `docs/swagger.json` or from a local run.

---

## TODO

- *Scaffolding*: generate a new service from this boilerplate.
- Optional tracing endpoint: drop the `TRACING_ENDPOINT` default and require it only when `TRACING_SAMPLE_RATIO` is above 0.
- Configurable limiter fail mode: choose *fail-open* or *fail-closed* through `RATELIMIT_FAIL_MODE`.
- Staged consumer retry: *redeliver* a failed message with *backoff*, *dead-lettering* it only after the attempts run out.
- Span accounting: count produced spans at `OnEnd`.
- Autoscaling with HorizontalPodAutoscaler: *horizontal scaling* of the Deployment's replicas from observed metrics.
- Network isolation with NetworkPolicy: *ingress* and *egress* rules that isolate this pod from unselected traffic.
- Manifest apply in CI: prove a cluster accepts the manifests and the rollout succeeds.
- Gateway API migration: replace the retired ingress-nginx with a maintained implementation.
