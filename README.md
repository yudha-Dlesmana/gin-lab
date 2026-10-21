# Gin Boilerplate

Boilerplate untuk service RESTful di Go. Repositori ini menyediakan infrastruktur .

| Komponen | Peran |
| --- | --- |
| Gin | HTTP framework; dua engine terpisah — publik dan admin |
| Postgres | Wajib. Didial saat startup; proses keluar kalau tidak terjangkau. |
| Redis, MinIO, RabbitMQ | Opsional (`REDIS_ENABLED`, `MINIO_ENABLED`, `RABBITMQ_ENABLED`) |
| OpenTelemetry, Prometheus | Lintas bagian, selalu terpasang; trace OTLP/HTTP saat endpoint diisi, registry Prometheus privat di port admin |
| Kubernetes | Artefak deploy di `deploy/`, divalidasi kubeconform dan di-apply ke cluster kind sekali pakai di CI |

- Go 1.27.2, module `gin-boilerplate`
- Latest release: `v0.2.0` (image di `ghcr.io/yudha-dlesmana/gin-boilerplate`)

---

## Isi

| Package | Isi |
| --- | --- |
| `cmd/server` | entry point: memuat config lalu menjalankan server atau menerapkan migrasi; anotasi swagger |
| `internal/app` | wiring: mendial koneksi, membangun modul, membuka kedua listener, shutdown dalam urutan terbalik |
| `internal/config` | pengaturan: memuat .env dan env var, memvalidasi saat startup, menyediakan nilai turunan |
| `internal/http/router` | routing: membangun engine publik dan admin, memasang modul di balik kontrak `Registrar` |
| `internal/http/middleware` | pipeline request: RequestID, Logger, Recovery, Auth, RateLimit, Timeout, MaxBody |
| `internal/http/bind` | binding request: mengonfigurasi validator saat startup, memetakan kegagalan binding ke `apperror` |
| `internal/validation` | aturan validasi: mengonfigurasi validator dan translator-nya, mendaftarkan aturan custom beserta pesannya |
| `internal/http/response` | envelope response: menulis body sukses dan error, memetakan `apperror` ke status, mencatat 5xx sekali |
| `internal/http/reqctx` | request context: membawa request id dan subject lewat `context.Context` |
| `internal/apperror` | error domain: mendefinisikan kode dan constructor, memetakannya ke status HTTP |
| `internal/infra` | koneksi: mendial Postgres, Redis, MinIO, dan RabbitMQ saat startup |
| `internal/transaction` | transaksi database: menjalankan closure dalam satu transaksi, membawanya lewat `context.Context` |
| `internal/messaging` | message broker: redial sendiri, publish dengan confirm, consume ke handler dengan retry dan DLQ |
| `internal/auth` | verifikasi token: mengambil JWKS, memverifikasi bearer token, sekaligus menjadi health check `jwks` |
| `internal/httpclient` | panggilan keluar: me-retry request idempotent, membuka circuit breaker, memetakan kegagalan ke `apperror` |
| `internal/health` | readiness: memeriksa dependensi secara paralel, melayani endpoint live dan ready, hanya menggagalkan ready untuk dependensi wajib, melaporkan draining |
| `internal/metrics` | instrumentasi: memiliki registry Prometheus privat, mengimplementasikan interface recorder yang dideklarasikan package lain, menyediakan `/metrics` |
| `internal/tracing` | ekspor trace: memasang sampler dan propagator, menambahkan exporter OTLP/HTTP saat endpoint diisi, menghitung setiap span yang dikirim |
| `internal/profiling` | pprof: melayani `net/http/pprof` di port admin, menerapkan rate profil yang dikonfigurasi |
| `internal/logging` | setup log: memilih level dan format, memasang logger global, menambahkan request id dan trace id dari context |
| `migrations` | riwayat skema: menyimpan file SQL golang-migrate, meng-embed-nya ke binary, menerapkannya lewat `Apply` tanpa menyentuh skema yang lebih baru |
| `docs` | OpenAPI hasil generate: dibangun ulang dari anotasi swag, tidak pernah diedit tangan |
| `deploy` | manifest Kubernetes: Deployment, Service, HTTPRoute dan Middleware Traefik, HPA, PDB, NetworkPolicy, PodMonitor, PrometheusRule; ConfigMap dan Secret disimpan sebagai contoh yang tidak di-track; `deploy/local` berisi config dan dependensi khusus kind |
| `make` | target Makefile: dipecah per topik — go, db, docker, k8s, dev, ci; `make/scripts` berisi SQL dan awk untuk `generate-model` |

<!--
# scaffold:drop-begin
-->
Khusus boilerplate ini, tidak ikut ke service hasil [Scaffolding](#scaffolding):

| Package | Isi |
| --- | --- |
| `internal/example` | modul contoh: mendaftarkan route dan message handler, men-cache di Redis, mengunggah ke MinIO, memanggil settlement lewat `httpclient` |
| `tools/scaffold` | scaffolding: menyalin boilerplate, membuang modul contoh, mengganti nama dan identitas, me-reset rilis; module Go terpisah |
<!--
# scaffold:drop-end
-->

Setiap package yang punya test menyimpannya di subfolder `test/` — `docs` satu-satunya pengecualian, karena hasil generate. Lihat [Tata letak test](#tata-letak-test).

---

## Menjalankan secara lokal

### Prasyarat

- Go 1.27.2+
- Docker — integration test menjalankan dependensi sungguhan lewat Testcontainers; target `image-*` juga butuh daemon
- jq — dipakai contoh `curl` di bawah; macOS 15+ sudah membawanya di `/usr/bin/jq`

CLI tools, dipasang dengan `go install` ke `$(go env GOPATH)/bin`:
```sh
go install github.com/air-verse/air@latest                                        # hot reload
go install github.com/swaggo/swag/cmd/swag@v1.16.6                                # dokumen OpenAPI
go install -tags 'pgx5' github.com/golang-migrate/migrate/v4/cmd/migrate@v4.19.1  # migrasi skema; build tag meng-compile driver-nya
GOTOOLCHAIN=go1.27.2 go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0  # linter dan formatter
go install github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0                    # validasi manifest
go install gorm.io/gen/tools/gentool@v0.0.3                                       # generate model dari tabel
go install golang.org/x/tools/cmd/goimports@v0.50.0                               # import + format file model hasil generate
go install golang.org/x/vuln/cmd/govulncheck@v1.6.0                               # scan kerentanan, sama dengan security.yml
```

`GOTOOLCHAIN` di baris golangci-lint wajib kalau Go lokal lebih tua dari go.mod. Di dalam repo, baris `go 1.27.2` di go.mod membuat `go` berpindah ke toolchain itu sendiri; `go install x@v` tidak membaca go.mod repo, jadi binary-nya di-build dengan Go lokal. golangci-lint yang di-build dengan Go lebih tua menolak repo ini (terukur dengan Go 1.26.6): `the Go language version (go1.26) used to build golangci-lint is lower than the targeted Go version (1.27.2)`.

Cek versi yang terpasang:
```sh
for t in air swag migrate golangci-lint kubeconform gentool goimports govulncheck; do
  printf '%-14s ' "$t"
  go version -m "$(command -v "$t")" | awk '$1=="mod"{print $2, $3; exit}'
done

migrate -help 2>&1 | grep 'Database drivers'
```

### Langkah

```sh
cp .env.example .env
# isi POSTGRES_USER, POSTGRES_PASSWORD, dan kredensial infra yang tetap dinyalakan
make migrate-up
make dev          # air, hot reload; atau: go run ./cmd/server
```

.env.example menyalakan semua fitur opsional. Mematikan satu fitur berarti mengosongkan seluruh grupnya — hapus baris-barisnya atau biarkan kosong; nilai yang tertinggal menggagalkan boot. Tapi jangan kosongkan kunci yang bergantung pada default: nilai yang dibaca dari .env mengalahkan default, jadi `LOG_LEVEL=` gagal validasi padahal baris yang tidak ada akan lolos.

Dengan `ENV=development`, `http://localhost:4041/` mengarah ke Swagger UI.

Melihat sekilas port admin ([Dua port](#dua-port)):

```sh
curl -s localhost:4040/health/ready | jq
curl -s localhost:4040/metrics | head
```

### Target Makefile

```
help              # Show available targets
ci                # Run every check CI runs, in the same order
check             # Compile + static analysis
test              # run unit test
test-race         # run unit test with the race detector
test-integration  # run integration test against throwaway containers
test-bench        # measure publish round-trip against a throwaway broker
test-layout       # fail if a test file sits outside its package's ./test folder
lint              # golangci-lint over everything
tidy              # clean go mod
deps-major        # List dependencies that have a newer major version
docs              # Regenerate OpenAPI spec into ./docs
docs-check        # Fail if docs/ is stale or hand edited
dev               # Run server with hot reload
```
<!--
# scaffold:drop-begin
-->
```
scaffold          # New service from this boilerplate
test-scaffold     # Scaffold into a temp dir, then build and test the result
```
<!--
# scaffold:drop-end
-->
```
migrate-create    # create a new migration: make migrate-create name=create_xxx_table
migrate-up        # apply all migration
migrate-down      # rollback 1 last migration
migrate-fix       # force schema version back to the last clean one
migrate-check     # dry-run every migration up, down, then up again on a throwaway database
migrate-version   # schema version
generate-model    # generate model: make table=... package=...
image             # Build the container image
image-run         # Run the image on the shared infra network
image-shell       # Open a shell inside the image
image-stop        # Stop the container with SIGTERM and let it drain
manifests         # Validate deploy/ against the Kubernetes schemas
cluster-up        # Create the local kind cluster and install metrics-server, the gateway, and the Prometheus Operator CRDs
metrics-install   # Install metrics-server into the local cluster and wait for it
gateway-install   # Install the Gateway API CRDs and Traefik into the local cluster and wait for it
crds-install      # Install the prometheus Operator CRDs, PodMonitor and PrometheusRule apply
image-load        # Build the image under the tag deploy/ names and load it into the local cluster
local-up          # Apply the local config and dependencies and wait until they are ready
deploy-check      # Apply deploy/, wait for the rollout, and reach the service through the gateway
cluster-down      # Delete the local kind cluster
```

Makefile menyusun `DB_URL` dari `.env` — override hanya kalau ingin menjangkau database lain.

`make image-run` memuat dua file env: `.env` untuk nilai-nilainya, lalu `.env.docker` untuk mengarahkan ulang host infra (`postgres`, `redis`, `rabbitmq`, `minio`, `jaeger`) ke nama mereka di network Docker.

### Tata letak test

Setiap file `_test.go` tinggal di subfolder `test/` milik package-nya dan berjalan dari luar package (`package xxx_test`). Apa pun yang butuh bagian internal lewat `export_bridge.go` — file di balik build tag `testbridge` yang mengekspor ulang identifier privat, sehingga tidak pernah masuk ke build produksi:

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

Bridge ini membungkus identifier privat di package yang sama alih-alih menjadikannya publik, jadi permukaan publik package bergantung pada build tag.

---

<!--
# scaffold:drop-begin
-->
## Scaffolding

Service baru dibuat dari checkout boilerplate ini:

```sh
make scaffold name=order-service out=../order-service                                      # module path = name
make scaffold name=order-service out=../order-service module=github.com/<user>/order-service
make test-scaffold                                                                          # scaffold ke folder sementara, lalu build dan test hasilnya
```

Tool-nya ada di `tools/scaffold`, module Go terpisah yang dijalankan dengan `go run -C tools/scaffold`. Yang dilakukannya:

- Memvalidasi input: `name` hanya huruf kecil, angka, dan `-`, diawali huruf, paling panjang 63 karakter; `module` harus import path yang sah; `out` belum boleh ada; sumbernya harus checkout `gin-boilerplate`.
- Menyalin file dari `git ls-files --cached --others --exclude-standard`, kecuali `tools/`. File yang di-ignore git, termasuk `.env`, tidak ikut.
- Membuang `internal/example/`, setiap `migrations/*.sql`, dan `cmd/server/test/scaffold_markers_test.go`, lalu menulis placeholder `migrations/000001_create_xxx_table.*`.
- Mengganti module path, nama `gin-boilerplate`, dan judul `Gin Boilerplate` — termasuk judul swagger dan judul README ini. `boilerplate` sebagai identitas data (`POSTGRES_NAME`, `RABBITMQ_EXCHANGE`, `RABBITMQ_QUEUE`, `MINIO_BUCKET`, `AUTH_AUDIENCE`) diganti hanya di `.env.example`, kedua ConfigMap, dan `internal/config/config.go`.
- Me-reset rilis: baris `Latest release:` di README menjadi `v0.1.0`, tag image di `deploy/deployment.yaml` menjadi `0.1.0`.

Kalau satu langkah gagal, folder `out` dihapus lagi.

Bagian yang hanya milik boilerplate ditandai di sumbernya dengan komentar satu baris `// scaffold:<verb>` di file Go dan `# scaffold:<verb>` di file lain — env, YAML, Makefile, Markdown. Pasangan `drop-begin` … `drop-end` membuang semua baris di antaranya; `keep <baris>` menulis `<baris>` tanpa penandanya. Tool hanya mengenali bentuk yang persis, dan sisanya ikut tersalin apa adanya, jadi `cmd/server/test/scaffold_markers_test.go` memeriksa setiap file di repo — README ini juga: baris yang menyerupai penanda tapi tidak persis sah, seperti spasi setelah titik dua, verb yang tidak dikenal, teks di belakang `drop-begin`, atau `//` di YAML, menggagalkan test. Di Markdown, penanda dibungkus komentar HTML (`<!--` di atasnya, `-->` di bawahnya) supaya tidak dirender sebagai heading; di service hasil scaffold yang tersisa hanya komentar kosong.

Commit service hasil scaffold sebelum `make image` atau `make image-load`. `TAG` berasal dari `git describe --always --dirty`; tanpa commit nilainya kosong, image di-build dengan `VERSION` kosong, dan binary berhenti dengan `Version is a required field`. Terukur di kind: `order-service` hasil scaffold lolos `make deploy-check`.

Database service baru tidak dibuat oleh aplikasi — lihat [Keterbatasan yang diketahui](#keterbatasan-yang-diketahui).

---
<!--
# scaffold:drop-end
-->

## Dua port

Service mendengarkan di dua port: port publik yang membawa modul bisnis, dan port admin yang membawa endpoint operasional — health probe, metrics, dan pprof — yang **tidak boleh** dibuka ke publik.

**Port publik (`PORT`, default 4041)**

- `/api/v1/...` — modul bisnis
- `/` dan `/swagger/*any` — hanya saat `ENV=development`

**Port admin (`ADMIN_PORT`, default 4040)**

- `GET /health/live` — `{"status":"up"}` selama proses hidup
- `GET /health/ready` — memeriksa setiap dependensi, tapi menjawab `503` hanya saat Postgres gagal atau pod sedang draining; Redis, RabbitMQ, MinIO, dan `jwks` dilaporkan dengan `"optional": true`
- `GET /metrics` — Prometheus
- `GET /debug/pprof/...` — set lengkap `net/http/pprof`

Engine admin hanya menjalankan `Recovery()` — tanpa auth, tanpa rate limit, tanpa trusted proxy. Di Kubernetes, port admin tidak dimasukkan ke Service; PodMonitor men-scrape pod secara langsung. `deploy/networkpolicy.yaml` tidak membuka port admin untuk pod mana pun, jadi Prometheus butuh aturan *ingress* tambahan sebelum scrape-nya sampai ([Deploy](#deploy)).

---

## Alur request

Handler dibungkus dari luar ke dalam:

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

Urutannya disengaja:

- `MaxBody` membungkus `Timeout` supaya body yang melebihi `HTTP_MAX_BODY_BYTES` ditolak sebelum menghabiskan jatah waktu handler.
- `RequestID` jalan pertama supaya setiap baris log, span, dan body error membawa id yang sama. `X-Request-Id` yang masuk dipakai ulang kalau formatnya valid; kalau tidak, `xid` baru dibuat.
- `Recovery` jalan di dalam `Metrics` supaya panic tetap tercatat sebagai 500, bukan hilang.
- `Auth` jalan sebelum `RateLimit` supaya kunci limit bisa berupa JWT subject, bukan IP saja.

### Envelope

Sukses:

```json
{ "data": { "...": "..." } }
```

Berhalaman (`response.Paginated`):

```json
{ "data": [], "meta": { "page": 1, "size": 20, "total": 137 } }
```

Error, ditulis oleh `response.Error`:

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

`details` dibatasi pada data yang aman untuk client. `cause` tidak diekspor, jadi hanya bisa sampai ke log:

| Status | Body yang dikirim ke client | `cause` |
| --- | --- | --- |
| 4xx | `code`, `message`, `details` bila ada | tidak pernah dicatat — kesalahan client bukan insiden |
| 5xx | `code`, `message` | dicatat sekali oleh `response.Error` sebagai `request failed`, beserta cause-nya |

### Kode error → status HTTP

| Kode | HTTP |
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

Kode yang tidak dikenal jatuh ke 500. Request yang tidak cocok dengan route mana pun mendapat envelope `NOT_FOUND`, bukan HTML default Gin.

### Auth

Aktif saat `AUTH_ENABLED=true`. Bearer token diverifikasi terhadap JWKS remote (`AUTH_JWKS_URL`), dengan `iss`, `aud`, dan algoritma dari `AUTH_ALGORITHMS` semuanya diperiksa. Subject yang terverifikasi masuk ke context lewat `reqctx.WithSubject`, dan handler membacanya kembali dengan `reqctx.Subject(ctx)`. Verifier ini sekaligus menjadi health checker `jwks`, jadi JWKS yang mati terlihat di `/health/ready` — sebagai pemeriksaan opsional, yang tidak mengeluarkan pod dari *rotation*.

Parser mewajibkan `exp` dan memberi toleransi 30 detik; JWKS diambil ulang setiap 15 menit.

Setiap penolakan dihitung di `auth_rejections_total{reason}` dengan himpunan label tertutup — `missing`, `malformed`, `signature`, `audience`, `issuer`, `expired`, `other` — sehingga pengirim token sampah tidak bisa menumbuhkan cardinality. Sebab penolakan hanya ditulis ke log di level debug: token kedaluwarsa itu kejadian rutin, dan isinya berasal dari input yang dikendalikan pemanggil, jadi mencatatnya per request berarti menyerahkan volume log ke orang luar. Yang dijawab metrik ini adalah pertanyaan yang berbeda: apakah penolakannya massal dan seragam. Rasio `audience`, `issuer`, atau `signature` yang tinggi berarti konfigurasi token tidak cocok dengan issuer, bukan client yang nakal — dan itulah yang dialertkan. Kegagalan menjangkau identity provider tidak ikut dihitung: itu 503, bukan token yang ditolak.

Route publik dideklarasikan oleh modul, bukan oleh router — lihat [Menambah modul](#menambah-modul).

### Rate limit

Aktif saat `RATELIMIT_ENABLED=true`, yang **mewajibkan `REDIS_ENABLED=true`** — config menolak start kalau Redis mati. Kuota disimpan di Redis (`redis_rate`), dengan kunci JWT subject. Request tanpa subject dicatat sebagai `skipped` dan diteruskan: pembatasan per asal adalah tugas gateway ([Deploy](#deploy)). Setiap response yang diputuskan limiter membawa `RateLimit-Limit`, `RateLimit-Remaining`, dan `RateLimit-Reset`; yang ditolak menambahkan `Retry-After`.

Saat pengecekan kuota gagal, `RATELIMIT_FAIL_MODE` yang menentukan: `open` meloloskan request tanpa kuota, `closed` menolaknya sebagai `UNAVAILABLE` (503). Penolakan fail-closed tidak membawa header `RateLimit-*` maupun `Retry-After` — limiter tidak pernah menjawab, jadi semua angka itu akan karangan. Di kedua mode, `ratelimit_degraded` berubah jadi 1 dan limiter mencatat warning sekali per transisi, bukan per request, dengan menyebut mode yang sedang berlaku. Pemulihannya simetris. Request yang context-nya sudah hilang dicatat sebagai `canceled` dan diteruskan tanpa disentuh, di kedua mode.

---

## Menambah modul

Modul sampai ke router lewat kontrak `router.Registrar`:
```go
type Registrar interface {
	Prefix() string
	RegisterRoutes(g *gin.RouterGroup)
}
```

Contoh:
```go
// internal/thing/route.go
func (h *Handler) Prefix() string { return "/thing" }

func (h *Handler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/:id", h.Get)
	g.POST("", h.Create)
}
```

Daftarkan di field `api` milik `buildModules`, di `internal/app/modules.go`. Setiap argumen `slices.Concat` adalah satu slice `router.Registrar`; modul yang punya lebih dari satu handler mengembalikan slice-nya sendiri:
```go
api: slices.Concat(
	[]router.Registrar{
		things.NewHandler(thingsSvc),
	},
	orders.Registrars(),
),
```

Router memasangnya di bawah `/api/v1/thing/...`.

<!--
# scaffold:drop-begin
-->
Modul contoh, `internal/example`, memakai pola itu: `example.New(example.Deps{...})` membangun service-nya sekali, lalu `Registrars()` dan `MessageHandlers()` menyerahkan route dan message handler-nya ke `buildModules`.
<!--
# scaffold:drop-end
-->

**Route publik.** Saat auth menyala tapi sebuah endpoint harus tetap terbuka, modulnya sendiri yang mendeklarasikan:
```go
func (h *Handler) PublicRoutes() []string {
	return []string{"POST " + h.Prefix()}
}
```

**Limit per route.** Route yang butuh limit lebih ketat mendeklarasikan limitnya sendiri:
```go
func (h *Handler) LimitedRoutes() map[string]middleware.RouteLimit {
	return map[string]middleware.RouteLimit{
		"GET " + h.Prefix() + "/:id": {Rate: 10, Burst: 10, Period: time.Minute},
	}
}
```

Router memvalidasi setiap deklarasi saat membangun engine. Startup berhenti pada:
- dua modul yang mengklaim satu prefix
- entri tanpa method, di map mana pun
- route yang dideklarasikan publik tapi tidak pernah didaftarkan
- route yang diberi kuota tapi tidak pernah didaftarkan
- satu route yang dilimit dua kali
- `Burst` di bawah 1, yang akan menolak setiap request selamanya
- `Period` nol, yang tidak akan membatasi apa pun

**Binding dan validasi.** `bind.Error` mengubah kegagalan binding menjadi `*apperror.Error`, yang lalu ditulis `response.Error` sebagai envelope dengan status yang sesuai:

```go
var in CreateUserInput
if err := c.ShouldBindJSON(&in); err != nil {
	response.Error(c, bind.Error(err))
	return
}
```

`bind.Error` bercabang berdasarkan tipe error: body melebihi batas (`PAYLOAD_TOO_LARGE`), kegagalan validasi per field (`VALIDATION_FAILED` dengan `details`), dan body yang tidak bisa di-parse — `VALIDATION_FAILED` lagi, tanpa `details` untuk dikembalikan.

Upload multipart menyimpan 1 MiB di memori — `MaxMultipartMemory` di engine — dan sisanya tumpah ke file sementara.

**Message handler.** Saat RabbitMQ menyala, modul mengembalikan map handler-nya:

```go
func (m *Module) MessageHandlers() map[string]messaging.Handler {
	return map[string]messaging.Handler{
		"user.created": m.svc.OnCreated,
	}
}
```

lalu map itu diserahkan ke `mergeHandlers(...)` di `internal/app/modules.go`:

```go
consumer := newConsumer(
	c, cfg, metricSvc, publisher,
	mergeHandlers(
		users.MessageHandlers(),
	),
)
```

Kunci map adalah routing key: consumer mencari routing key pesan yang masuk dan menjalankan handler yang ditemukannya. Kunci yang tidak didaftarkan siapa pun di-nack ke DLQ sebagai `unhandled`. `mergeHandlers` menggabungkan map dari setiap modul; routing key yang diklaim dua modul membuat startup panic dengan `messaging: routing key <key> has two handlers`.

Handler yang mengembalikan error dicoba lagi ([Messaging](#messaging-opsional)), jadi handler harus *idempotent*: pesan yang sama bisa sampai lebih dari sekali. `Message.Attempt` memberi tahu percobaan ke berapa yang sedang berjalan, dimulai dari 1. Error yang tidak akan sembuh dengan menunggu — body yang tidak bisa di-parse, misalnya — dibungkus dengan `messaging.ErrPermanent`, supaya langsung masuk DLQ tanpa menghabiskan jatah percobaan:

```go
if err := json.Unmarshal(m.Body, &in); err != nil {
	return fmt.Errorf("decode user.created: %w: %w", messaging.ErrPermanent, err)
}
```

---

## Konfigurasi

`config.Load` membaca environment, lalu `.env`, lalu default-nya sendiri, dan memvalidasi lewat struct tag `validate` serta aturan level struct: pelanggaran apa pun menghentikan proses sebelum ada yang didial:

```
ERROR fatal error="\n - HTTP_HANDLER_TIMEOUT must be less than WriteTimeout\n - POSTGRES_USER is a required field"
```

Dua hal tentang baris itu. Ia berasal dari handler default slog, bukan yang dipasang `logging.Setup` — kegagalan config terjadi sebelum logger dibangun, jadi newline-nya muncul ter-escape. Dan pesan lintas field menyebut field Go yang dibandingkan (`WriteTimeout`), bukan env var-nya: fungsi nama tag mengganti nama field yang gagal, bukan parameternya. Aturan feature flag tetap jelas, karena flag-nya tertulis di tag itu sendiri:

```
 - AUTH_JWKS_URL is required while AUTH_ENABLED is true
 - REDIS_PORT must stay unset while REDIS_ENABLED is false
```

Aturan validasi lintas field:

- `ADMIN_PORT` ≠ `PORT`
- `HTTP_READ_HEADER_TIMEOUT` ≤ `HTTP_READ_TIMEOUT` ≤ `HTTP_WRITE_TIMEOUT`
- `HTTP_HANDLER_TIMEOUT` < `HTTP_WRITE_TIMEOUT`
- `SHUTDOWN_DRAIN_DELAY` ≤ `SHUTDOWN_TIMEOUT`
- `POSTGRES_MAX_IDLE_CONNECTIONS` ≤ `POSTGRES_MAX_OPEN_CONNECTIONS`
- `RABBITMQ_RECONNECT_MAX_DELAY` ≥ `RABBITMQ_RECONNECT_BASE_DELAY`
- `TRACING_SAMPLE_RATIO` di atas 0 mewajibkan `TRACING_ENDPOINT` — sampler yang memulai trace butuh tempat untuk mengirimnya. Kebalikannya diperbolehkan: `ParentBased` menyerahkan trace masuk yang sampled ke exporter berapa pun ratio-nya, jadi collector tanpa sampling berarti service yang hanya meneruskan apa yang datang
- `RATELIMIT_ENABLED=true` mewajibkan `REDIS_ENABLED=true` — Redis menyimpan state limiter
- **budget outbound** (`OUTBOUND_*`): `MAX_ATTEMPTS × TIMEOUT` ditambah backoff (`RETRY_BASE_DELAY`) harus tetap di bawah `HTTP_HANDLER_TIMEOUT`, supaya retry tidak pernah menghabiskan deadline request yang dilayaninya

Aturan rate limit, tracing, dan budget outbound membandingkan field antar struct, yang tidak terjangkau tag. Aturan-aturan itu ada di `configInvariants` dan menyebut env var yang melanggar.

Fitur opsional divalidasi dengan tag custom, `requiredifon` dan `excludedunlesson`, yang menyebut flag lewat nama env var-nya. Setiap field `AUTH_*`, `RATELIMIT_*`, `REDIS_*`, `RABBITMQ_*`, dan `MINIO_*` harus tetap kosong selama `*_ENABLED` miliknya `false`. Setiap field kecuali `REDIS_PASSWORD` dan `REDIS_DB` menjadi wajib begitu flag-nya `true`. "Kosong" di sini berarti zero value, jadi baris kosong memenuhi aturan sama seperti baris yang tidak ada.

Kosong dan tidak ada menjadi berbeda begitu default terlibat. Environment variable yang kosong dihitung sebagai tidak diset — viper membiarkan `AllowEmptyEnv` mati, jadi default tetap berlaku — sementara baris kosong di `.env` berasal dari file config dan mengalahkan default. Kekosongan yang sama berarti dua hal berbeda tergantung di mana ia berada.

Nilai yang diperiksa terhadap himpunan tetap:

| Variabel | Diterima |
| --- | --- |
| `ENV` | `development`, `production` |
| `LOG_LEVEL` | `debug`, `info`, `warn`, `error` |
| `POSTGRES_SSL_MODE` | `disable`, `require`, `verify-ca`, `verify-full` |
| `AUTH_ALGORITHMS` | `RS256`, `RS384`, `RS512`, `ES256`, `ES384`, `ES512` |
| `MINIO_USE_SSL` | `true`, `false` |
| `RATELIMIT_FAIL_MODE` | `open`, `closed` |

Nilai yang diperiksa terhadap rentang:

| Variabel | Rentang |
| --- | --- |
| `OUTBOUND_MAX_ATTEMPTS` | 1–5 |
| `REDIS_DB` | 0–15 |
| `RABBITMQ_PREFETCH` | 1–1000 |
| `RABBITMQ_MAX_ATTEMPTS` | 1–10 |
| `TRACING_SAMPLE_RATIO` | 0–1 |
| `HTTP_MAX_HEADER_BYTES` | ≥ 4096 |
| `HTTP_MAX_BODY_BYTES` | ≥ 1024 |
| `OUTBOUND_BREAKER_FAILURES`, `RATELIMIT_RPS`, `RATELIMIT_BURST`, `POSTGRES_MAX_OPEN_CONNECTIONS`, `REDIS_POOL_SIZE` | ≥ 1 |
| `PPROF_BLOCK_PROFILE_RATE`, `PPROF_MUTEX_PROFILE_FRACTION`, `POSTGRES_MAX_IDLE_CONNECTIONS` | ≥ 0 |

Durasi diperiksa terhadap batas bawah:

| Batas bawah | Variabel |
| --- | --- |
| 1s | `HTTP_READ_HEADER_TIMEOUT`, `HTTP_READ_TIMEOUT`, `HTTP_WRITE_TIMEOUT`, `HTTP_HANDLER_TIMEOUT`, `HTTP_IDLE_TIMEOUT`, `STARTUP_TIMEOUT`, `SHUTDOWN_TIMEOUT`, `OUTBOUND_BREAKER_RESET`, `POSTGRES_CONNECTION_MAX_LIFETIME` |
| 100ms | `OUTBOUND_TIMEOUT`, `RABBITMQ_PUBLISH_TIMEOUT`, `RABBITMQ_RECONNECT_BASE_DELAY`, `RABBITMQ_RETRY_DELAY` |
| 10ms | `OUTBOUND_RETRY_BASE_DELAY`, `REDIS_DIAL_TIMEOUT`, `REDIS_READ_TIMEOUT`, `REDIS_WRITE_TIMEOUT` |
| 0s | `SHUTDOWN_DRAIN_DELAY` — satu-satunya yang boleh nol |

`RABBITMQ_RECONNECT_MAX_DELAY` tidak punya batas bawah sendiri; ia hanya harus paling sedikit `RABBITMQ_RECONNECT_BASE_DELAY`. `RABBITMQ_RETRY_DELAY` juga punya batas atas, 15m.

Sebagian nilai diperiksa bentuknya, bukan besarnya:

| Variabel | Bentuk |
| --- | --- |
| `PORT`, `ADMIN_PORT`, `POSTGRES_PORT`, `REDIS_PORT`, `RABBITMQ_PORT` | numerik |
| `AUTH_JWKS_URL`, `TRACING_ENDPOINT` | URL dengan skema `http` atau `https`, diperiksa hanya saat nilainya diisi |
| `TRUSTED_PROXIES` | daftar CIDR; `0.0.0.0/0` dan `::/0` ditolak |

Biarkan `TRUSTED_PROXIES` kosong kalau tidak ada proxy di depan.

Field rahasia memakai `config.Secret`: `String()`, `GoString()`, dan `MarshalJSON()` semuanya mengembalikan `[REDACTED]`, jadi tidak pernah bocor lewat `%v` atau dump JSON. Panggil `.Reveal()` saat nilai aslinya dibutuhkan. Tidak satu pun kredensial di bawah punya default.

| Variabel | Disamarkan | Wajib |
| --- | --- | --- |
| `POSTGRES_USER` | tidak | selalu |
| `POSTGRES_PASSWORD` | ya | selalu |
| `REDIS_PASSWORD` | ya | tidak pernah |
| `RABBITMQ_PASSWORD` | ya | bersama `RABBITMQ_ENABLED` |
| `MINIO_ACCESS_KEY` | tidak | bersama `MINIO_ENABLED` |
| `MINIO_SECRET_KEY` | ya | bersama `MINIO_ENABLED` |


Daftar variabel lengkap ada di [.env.example](.env.example). Grupnya: `HTTP_*`, `OUTBOUND_*`, `AUTH_*`, `RATELIMIT_*`, `STARTUP_*`, `SHUTDOWN_*`, `POSTGRES_*`, `REDIS_*`, `RABBITMQ_*`, `MINIO_*`, `TRACING_*`, `PPROF_*`, ditambah yang berdiri sendiri: `SERVICE_NAME`, `ENV`, `LOG_LEVEL`, `PORT`, `ADMIN_PORT`, dan `TRUSTED_PROXIES`.

<!--
# scaffold:drop-begin
-->
`SETTLEMENT_URL` milik modul contoh: base URL layanan settlement yang dipanggil lewat `httpclient`, divalidasi sebagai URL `http`/`https` hanya saat diisi. Kosong berarti client-nya tidak dibangun. `.env.example` mengisinya `http://localhost:8080`; kedua ConfigMap membiarkannya kosong.
<!--
# scaffold:drop-end
-->

Postgres wajib: database didial di `app.New`, jadi `POSTGRES_*` divalidasi di setiap boot.

Fitur opsional mati secara default di kode: `AUTH_ENABLED`, `RATELIMIT_ENABLED`, `REDIS_ENABLED`, `RABBITMQ_ENABLED`, `MINIO_ENABLED`. `.env.example` menyalakan semua flag-nya dengan setiap grup terisi.

Tracing juga opsional, lewat nilai, bukan flag. `TRACING_SAMPLE_RATIO=0` menghentikan service ini memulai trace sendiri; `TRACING_ENDPOINT` yang kosong menghentikannya mengekspor trace yang datang. Endpoint diperiksa bentuknya saat diisi, dan baru dituntut begitu ratio di atas 0.

---

## Observability

**Log.** slog, JSON di production dan teks di development. Setiap record membawa `service` dan `version`; `request_id`, `trace_id`, dan `span_id` menyusul saat context menyimpannya. Korelasi itu dipasang oleh handler, bukan dibawa logger yang dioper dari tangan ke tangan — panggilan yang menerima context (`slog.InfoContext(ctx, ...)`) terkorelasi dari layer mana pun, sementara `slog.Info(...)` tanpa context kehilangan ketiga id itu tanpa memberi tahu.

Baris akses dari `Logger()` memakai pesan `request`, dengan `method`, `path`, `status`, `latency`, dan `ip`; `sub` dan `query` ikut saat diisi. Saat handler kehabisan waktu, `status` yang dicatat dipaksa menjadi 504 — handler sudah ditinggalkan, jadi status apa pun yang sempat ditulisnya tidak lagi sama dengan yang diterima client. Level-nya warn untuk 5xx dan info untuk yang lain. Baris `error` untuk 5xx ditulis sekali, oleh `response.Error`, beserta cause-nya. Jadi satu request gagal menghasilkan tepat satu baris error, bukan dua.

**Trace.** OTLP/HTTP ke `TRACING_ENDPOINT` saat diisi (path `/v1/traces`), di-sample oleh `ParentBased(TraceIDRatioBased(TRACING_SAMPLE_RATIO))`, dipropagasi sebagai W3C `traceparent` plus baggage. Tanpa endpoint, `TracerProvider` dibangun tanpa exporter dan sisanya tetap: sampler yang sama memutuskan, propagator yang sama menyuntikkan, dan span yang tercatat dibuang saat `End` alih-alih dikirim. Instrumentasi ada di HTTP masuk (otelgin, dengan `/swagger` disaring), GORM (otelgorm), Redis (redisotel), HTTP keluar (otelhttp — termasuk client MinIO), dan RabbitMQ, tempat header trace disuntikkan saat publish dan diekstrak saat consume, sehingga satu trace membentang melewati broker.

Exporter dibungkus sebuah counter: `tracing_spans_exported_total{result}` memisahkan span yang terkirim dari yang ditolak. Kegagalan ekspor juga muncul sebagai baris warn bernama `otel`, tapi baris log tidak bisa dimasukkan ke `rate()` dan tidak membawa rasio ok:error — alert "collector mati" di `prometheusrule.yaml` bersandar pada metrik, bukan log. Counter kedua duduk di depannya: `tracing_span_recorded_total` menghitung setiap span yang selesai dicatat SDK, di `OnEnd`, sebelum antrean batch. Jarak di antara keduanya adalah span yang dibuang `BatchSpanProcessor` saat *queue overflow*. Span yang di-drop sampler tidak pernah sampai ke `OnEnd` sama sekali, jadi di `TRACING_SAMPLE_RATIO=0` tanpa parent yang sampled, kedua counter membaca 0, bukan angka kecil.

**Metrics.** Registry privat — bukan `prometheus.DefaultRegisterer` — ditambah collector Go dan process, disediakan di port admin:

| Metrik | Label | Arti |
| --- | --- | --- |
| `http_request_duration_seconds` | `method`, `path`, `status` | histogram latensi request publik |
| `http_requests_in_flight` | — | request yang sedang dilayani |
| `auth_rejections_total` | `reason`: missing, malformed, signature, audience, issuer, expired, other | bearer token yang ditolak, per sebab |
| `ratelimit_decisions_total` | `result`: allow, deny, error, canceled, skipped | keputusan limiter |
| `ratelimit_degraded` | — | 1 selama limiter tidak bisa menjangkau Redis |
| `tracing_span_recorded_total` | — | span yang selesai dicatat SDK, sebelum exporter |
| `tracing_spans_exported_total` | `result`: ok, error | span terkirim versus ditolak |
| `app_feature_enabled` | `feature`: redis, rabbitmq, minio, auth, ratelimit, tracing | 1 saat fitur terpasang di pod ini |
| `messaging_published_total` | `result`: published, nacked, unroutable, failed | hasil publish |
| `messaging_consumed_total` | `result`: handled, retried, unhandled, rejected | hasil consume |

Label `path` membawa template route Gin, dan request yang tidak cocok dengan route mana pun dicatat sebagai `unmatched`, jadi pemindaian URL acak tidak bisa meledakkan cardinality. Request yang kehabisan waktu juga dicatat sebagai 504 di sini, sama dengan baris akses. Metrik berlabel `result` dan `feature` didaftarkan lebih dulu di 0 supaya `rate()` tidak buta di menit-menit pertama; histogram HTTP tidak, karena kombinasi `method`/`path`/`status` baru lahir bersama request pertama yang cocok.

`app_feature_enabled` menjawab pertanyaan yang terus muncul di tengah insiden: apakah fitur ini benar-benar hidup di pod itu, atau config-nya salah? `deploy/prometheusrule.yaml` sudah membawa alert atas metrik-metrik ini — lebih dari 5% request dijawab 5xx, p99 latensi di atas 1 detik, sebagian besar trafik ditolak karena `aud`/`iss`/tanda tangan, fitur mati (`AuthDisabled`, `RateLimitDisabled`, `RedisDisabled`, `RabbitMQDisabled`, `MinioDisabled`), limiter yang tidak bisa menjangkau Redis, limiter yang error, limiter yang tidak menghitung apa pun padahal menyala, pod yang melayani trafik tanpa collector terkonfigurasi, ekspor span yang gagal, span yang dibuang sebelum sampai ke exporter, publish yang gagal, publish yang tidak bisa dirutekan, dan consumer yang terus melakukan dead-letter — `retried` tidak dihitung, karena pesan yang dijadwalkan ulang belum hilang.

**pprof.** Selalu ada di port admin. `PPROF_BLOCK_PROFILE_RATE` dan `PPROF_MUTEX_PROFILE_FRACTION` default-nya 0 — mati — karena keduanya memakan biaya runtime. Keduanya diterapkan sekali saat boot, jadi menyalakan salah satunya berarti mengubah env dan me-restart pod, bukan membalik saklar di proses yang hidup; kembalikan ke 0 begitu investigasi selesai.

Catatan: `/debug/pprof/profile` dan `/debug/pprof/trace` berjalan 30 detik secara default sementara `HTTP_WRITE_TIMEOUT` 20 — server admin dibangun dari `HttpConfig` yang sama dengan server publik, tanpa grup env sendiri. Minta durasi yang lebih pendek:

```sh
curl -o cpu.pprof 'localhost:4040/debug/pprof/profile?seconds=15'
```

Indeksnya ada di `/debug/pprof/` dengan garis miring di akhir; tanpa itu Gin menjawab dengan redirect, dan `curl -o` menyimpan body redirect itu, bukan profilnya.

---

## Messaging (opsional)

Aktif saat `RABBITMQ_ENABLED=true`.

**Koneksi.** `messaging.Conn` menjalankan supervisor sendiri yang hidup lebih lama dari context boot: saat koneksi putus, ia redial dengan backoff dari `RABBITMQ_RECONNECT_BASE_DELAY` sampai `RABBITMQ_RECONNECT_MAX_DELAY` — dengan jitter antara setengah dan penuh supaya pod tidak redial serempak — lalu mendeklarasikan topologi lagi; setiap percobaan dial dibatasi 15 detik. Setelah start pertama, kegagalan broker tidak membunuh proses; `/health/ready` yang melaporkannya. Dial pertama berbeda: kalau gagal, boot berhenti di situ.

**Topologi** dideklarasikan saat connect: topic exchange dengan queue utama yang di-bind ke `#`, pasangan retry `<exchange>.retry` / `<queue>.retry` di fanout exchange, dan pasangan dead letter `<exchange>.dlq` / `<queue>.dlq` di fanout exchange. Bind ke `#` berarti broker mengirim setiap routing key ke satu queue itu — penyaringan terjadi di map handler, bukan di broker, dan dari situlah jalur `unhandled` berasal.

**Publish** memakai publisher confirm dan mendengarkan `Return` — pesan yang tidak bisa dirutekan dihitung sebagai kegagalan (`unroutable`), bukan sukses diam-diam. Timeout per publish: `RABBITMQ_PUBLISH_TIMEOUT`.

**Consume** baru hidup begitu ada handler yang didaftarkan: consumer hanya dibangun oleh `newConsumer` saat map hasil `mergeHandlers(...)` di `internal/app/modules.go` tidak kosong — selama map itu kosong, publisher tetap jalan, tapi tidak ada yang mendengarkan queue. Cara mendaftarkannya ada di [Menambah modul](#menambah-modul). Consumer memakai prefetch `RABBITMQ_PREFETCH`; setiap pesan berjalan di bawah timeout handler 30 detik — konstanta di `internal/messaging`, bukan env var — dan consumer span yang bergabung dengan trace publisher.

**Retry.** Saat handler mengembalikan error — termasuk karena kehabisan waktu — consumer mem-publish salinan pesan ke `<exchange>.retry` dengan header `x-retry-attempt` yang dinaikkan satu, menunggu confirm, lalu meng-ack pesan aslinya (`retried`). Salinan itu menunggu di `<queue>.retry` selama `RABBITMQ_RETRY_DELAY`, lalu di-dead-letter kembali ke exchange utama dengan routing key, `MessageId`, dan header trace yang sama, dan handler dicoba lagi. Jedanya dipasang di properti `expiration` setiap pesan, bukan sebagai argumen queue: deklarasi ulang queue dengan argumen berbeda ditolak broker (`406 PRECONDITION_FAILED`), jadi jeda yang disimpan di queue tidak bisa diubah tanpa menghapus queue-nya. Karena semua pesan membawa jeda yang sama, pesan kedaluwarsa sesuai urutan masuknya. Jumlah percobaan dihitung dari header milik sendiri, bukan `x-death`: broker tidak menaikkan `x-death` untuk pesan yang di-publish ulang oleh client.

Jeda-nya tetap, bukan *backoff*: gangguan yang lebih panjang dari `RABBITMQ_MAX_ATTEMPTS × RABBITMQ_RETRY_DELAY` tetap berakhir di DLQ. Dengan nilai di `.env.example` (8 percobaan, jeda 10m), sebuah pesan bisa bertahan sampai 70 menit sebelum menyerah. Queue utama tidak diubah sama sekali — argumennya sama dengan sebelum retry ada — jadi broker yang sudah berjalan menerima topologi baru tanpa 406.

Tiga jalur menuju DLQ, semuanya di-nack tanpa requeue: percobaan terakhir gagal atau handler menandai error-nya `messaging.ErrPermanent` (`rejected`), salinan retry tidak bisa di-publish (`rejected`), atau routing key tidak punya handler terdaftar (`unhandled`). Tidak ada loop retry tanpa akhir, dan pesan nyasar tidak menumpuk di queue tanpa ketahuan.

Saat shutdown, consumer dihentikan paling awal, sebelum drain delay, supaya pesan yang sedang diproses selesai sebelum koneksi ditutup.

---

## Outbound client

`httpclient.New(cfg.Outbound, baseURL)` merakit `http.Client` dari rantai transport, dari yang terluar:

```
retry (OUTBOUND_MAX_ATTEMPTS; OUTBOUND_TIMEOUT per attempt, backoff OUTBOUND_RETRY_BASE_DELAY)
  └─ circuit breaker (OUTBOUND_BREAKER_FAILURES, reset OUTBOUND_BREAKER_RESET)
       └─ X-Request-Id propagation
            └─ otelhttp
```

- Redirect tidak diikuti (`ErrUseLastResponse`), dan setiap status ≥ 300 diperlakukan sebagai error — 3xx kembali sebagai `INTERNAL`, sementara status dan header `Location`-nya tetap bisa dibaca lewat `Result`.
- Body response dibatasi 4 MiB; body error yang dibaca untuk pesan dibatasi 4 KiB.
- Retry terbatas pada method idempotent — GET, HEAD, PUT, DELETE, OPTIONS; POST tidak pernah diulang. Status yang memicu retry: 408, 429, 500, 502, 503, 504.
- Pemetaan ke kode error lebih luas dari itu: 408, 429, dan setiap status ≥ 500 menjadi `UNAVAILABLE`, sisanya `INTERNAL` — keduanya dengan `ResponseError` sebagai cause. Jadi 501 dipetakan ke `UNAVAILABLE` tapi tidak pernah di-retry.
- Backoff eksponensial, dengan jitter antara setengah dan penuh; saat response membawa `Retry-After` (detik atau HTTP-date), nilai itu yang menang, dibatasi 30 detik.
- Breaker terbuka setelah `OUTBOUND_BREAKER_FAILURES` kegagalan beruntun; setelah `OUTBOUND_BREAKER_RESET` ia pindah ke half-open dan baru tertutup saat percobaan berikutnya berhasil. Status sementara dihitung sebagai kegagalan breaker walaupun response-nya tetap diserahkan ke pemanggil, dan tidak ada retry selama breaker terbuka.
- `X-Request-Id` diteruskan hanya saat context request membawanya — panggilan di luar siklus request berangkat tanpa id itu.
- Deadline context dipetakan ke `DEADLINE_EXCEEDED`, pembatalan ke `CANCELED`.

Karena config memvalidasi budget outbound, retry × timeout tidak pernah bisa melampaui `HTTP_HANDLER_TIMEOUT`. Penjaga kedua berjalan saat runtime: percobaan berikutnya dilewati saat sisa deadline tidak cukup untuk satu timeout penuh ditambah jedanya.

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

<!--
# scaffold:drop-begin
-->
Di boilerplate ini, `buildModules` juga membangun client settlement (saat `SETTLEMENT_URL` diisi) dan modul contoh.
<!--
# scaffold:drop-end
-->

### Shutdown

`SIGINT` atau `SIGTERM` memulai urutan berikut, dibatasi oleh `SHUTDOWN_TIMEOUT`:

1. `health.Drain()` — `/health/ready` langsung menjawab `503 draining`
2. consumer RabbitMQ berhenti dan menunggu handler yang sedang berjalan
3. tunggu `SHUTDOWN_DRAIN_DELAY`, jeda yang memberi load balancer waktu mengeluarkan pod dari rotasi sebelum listener ditutup
4. `Shutdown` pada server publik, lalu pada server admin
5. setiap closer berjalan dalam urutan registrasi **terbalik**: listener admin, listener publik, publisher, auth, rabbit, redis, postgres, dan flush tracing terakhir, supaya span dari langkah-langkah sebelumnya tetap keluar dari proses

<!--
# scaffold:drop-begin
-->
Client settlement milik modul contoh menambah satu closer, di antara listener publik dan publisher.
<!--
# scaffold:drop-end
-->

Flush tracing satu-satunya pengecualian dari budget itu: closer-nya membuka context baru dengan `SHUTDOWN_TIMEOUT` penuh, supaya span terakhir tidak hilang hanya karena jam shutdown sudah habis. Kasus terburuk teoritisnya mendekati dua kali `SHUTDOWN_TIMEOUT`.

MinIO tidak punya closer: client-nya stateless, tanpa pool yang perlu dilepas.

Di Kubernetes, `terminationGracePeriodSeconds: 45` harus lebih besar dari `SHUTDOWN_TIMEOUT` (30s). Di lokal, `make image-stop` memakai `docker stop -t 35`.

---

## Migrasi

File SQL ada di `migrations/` dan di-embed ke binary dengan `go:embed`. Ada dua cara menjalankannya:

```sh
make migrate-up                 # CLI golang-migrate, untuk kerja lokal
./server migrate                # subcommand binary, dipakai init container
```

Keduanya menerapkan migrasi yang sama, tapi membacanya dari tempat berbeda: CLI dari file di `migrations/`, binary dari salinan yang di-embed saat build. Karena itu file `.sql` baru tidak terlihat oleh `./server migrate` sampai binary di-build ulang, dan init container hanya menerapkan apa yang ada saat image-nya dibangun. `./server migrate` memuat config yang sama dengan server, jadi init container di `deploy/deployment.yaml` memakai ulang `envFrom` yang identik — tidak ada DSN kedua yang bisa melenceng. DSN itu ditulis ulang ke skema `pgx5://` supaya golang-migrate menggerakkan database lewat driver pgx yang sama dengan aplikasi.

`./server migrate` memanggil `migrations.Apply`, yang membandingkan versi skema di database dengan versi tertinggi yang di-embed sebelum menjalankan `Up`, lalu melaporkan satu dari tiga hasil:

| Hasil | Log init container | Keluar |
| --- | --- | --- |
| `Migrated` | `schema migrated` | 0 |
| `UpToDate` | `schema already up to date` | 0 |
| `SchemaAhead` — skema lebih baru dari binary, dan tidak dirty | warn `schema is newer than this binary, leaving it as is`, dengan `schema_version` dan `binary_latest` | 0 |

Tanpa pengecekan itu, image lama yang dijalankan di atas skema yang lebih baru gagal dengan `no migration found for version N`, dan init container-nya tidak pernah selesai. Migrasi yang hilang di bawah versi tertinggi tetap error: itu bukan skema yang lebih baru, melainkan file yang seharusnya ada. `migrations/test/apply_test.go` membuktikan ketiganya terhadap Postgres sungguhan.

Membuat migrasi baru:

```sh
make migrate-create name=create_users_table
```

Service hasil scaffold mulai dengan placeholder `migrations/000001_create_xxx_table.*`; hapus saat modul pertama masuk.

<!--
# scaffold:drop-begin
-->
Di boilerplate ini, `migrations/` berisi skema modul contoh: `000001` membuat enum serta tabel `resources`, `requests`, dan `request_lines`, `000002` mengisi `resources`, dan `000003` menambah `idempotency_key` ke `requests` beserta unique index-nya. Ketiganya dibuang scaffold bersama `internal/example`.
<!--
# scaffold:drop-end
-->

---

## Generate model

Model GORM dibuat dari skema database, bukan ditulis tangan. Satu package mendapat satu file, `internal/<package>/model.gen.go`, yang ditulis ulang utuh setiap kali generate:

```sh
make migrate-up                                              # skema DB harus sudah terbaru
make generate-model table=items,orders,order_items package=order
make generate-model table=payments package=order             # menambah tabel: cukup tabel yang baru
make generate-model package=order                            # refresh semua tabel yang sudah ada di file
```

Daftar tabel diambil dari file yang sudah ada — blok `TableNameXxx = "..."` — lalu digabung dengan `table=`. Karena itu tabel lama tidak perlu disebut lagi, dan `table=` hanya wajib saat file belum ada. Urutan di `table=` tidak berpengaruh: model diurutkan menurut nama struct.

### Alur

```text
make generate-model table=... package=...
 │
 ├─ KNOWN   ← sed: TableNameXxx = "..." dari model.gen.go yang lama
 ├─ TABLES  ← KNOWN ∪ table=, sort -u
 │
 ├─ gentool ─────────────── satu file per tabel ──────────┐
 ├─ enum_list.sql → enum.sql ── satu file per enum ───────┤  $T/parts/*.go
 ├─ relation.sql ─── FK antar tabel ──────────────────────┼─ $T/relations
 ├─ enum_column.sql ─ kolom yang bertipe enum ────────────┼─ $T/enum_columns
 │                                                        ▼
 ├─ urutkan file menurut nama struct (enum paling atas)
 ├─ strip.awk       buang package, import, header per file
 ├─ group.awk       satukan TableName ke satu blok const; struct + method berpasangan
 ├─ relation.awk    sisipkan field relasi dari $T/relations
 ├─ enum_field.awk  ganti string → tipe enum dari $T/enum_columns
 ├─ goimports       tambah import, rapikan format
 │
 └─ mv → internal/<package>/model.gen.go
```

Semua langkah berjalan di folder sementara (`mktemp -d`) di bawah `set -e`: satu langkah gagal berarti `model.gen.go` yang lama tidak disentuh. Script-nya ada di `make/scripts/`; `gentool` dan `goimports` dipasang lewat [Prasyarat](#prasyarat).

### Yang dihasilkan

| Sumber di Postgres | Hasil di Go |
|---|---|
| tabel `items` | `type Item struct`, `TableNameItem`, `func (*Item) TableName()` |
| `CREATE TYPE item_category AS ENUM (...)` | `type ItemCategory string` + const per nilai, urutan sama dengan SQL |
| kolom bertipe enum | field bertipe enum (`Category ItemCategory`), bukan `string` |
| FK `order_items.order_id → orders.id` | `OrderItem.Order` (*belongs-to*) dan `Order.OrderItems` (*has-many*) |

Field relasi membawa tag `json:"...,omitzero"`, jadi relasi yang tidak di-`Preload` tidak muncul di JSON.

### Aturan

- `model.gen.go` jangan diedit — perubahan hilang di generate berikutnya. Method, logic, dan struct lain ditulis di file terpisah dalam package yang sama.
- Setelah migration berubah: `make migrate-up` (atau down lalu up kalau file migration lama yang diubah), lalu `make generate-model package=<package>`.
- Menghapus tabel dari model tidak bisa lewat `table=`: hapus `model.gen.go`, lalu generate ulang dengan daftar yang diinginkan.
- Nama tabel yang salah atau belum ada membuat `gentool` panic (`generate struct fail`); `model.gen.go` tetap utuh.
- Relasi hanya dibuat untuk FK satu kolom yang kedua tabelnya ikut di-generate; sisi induk selalu dianggap *has-many*.

---

## Deploy

Manifest di `deploy/`: `deployment.yaml`, `service.yaml`, `httproute.yaml`, `hpa.yaml`, `configmap.yaml.example`, `secret.yaml.example`, `pdb.yaml`, `networkpolicy.yaml`, `podmonitor.yaml`, `prometheusrule.yaml`. Yang hanya dibutuhkan cluster kind disimpan terpisah, di `deploy/local/` ([Dependensi lokal](#dependensi-lokal)).

`configmap.yaml` dan `secret.yaml` **tidak** di-track di git. Salin dari file `.example`:

```sh
cp deploy/configmap.yaml.example deploy/configmap.yaml
cp deploy/secret.yaml.example deploy/secret.yaml
# isi placeholder <...>: host database, JWKS, CIDR proxy, kredensial
```

Baris kosong di ConfigMap tidak sama dengan "tidak diset". Untuk kunci yang punya default, viper mengabaikan environment variable yang kosong dan default tetap berlaku; untuk kunci wajib tanpa default — `POSTGRES_USER`, `POSTGRES_PASSWORD`, atau field grup yang flag-nya `true` — validasi gagal. Untuk fitur yang dimatikan, barisnya boleh dihapus atau dibiarkan kosong: `excludedunlesson` hanya meminta zero value, dan keduanya memenuhinya. `.env` lokal berperilaku berbeda, karena nilai kosong di sana berasal dari file config, dan file mengalahkan default.

`Service` adalah ClusterIP di port `4041`; yang menghadap ke luar adalah `httproute.yaml` — HTTPRoute Gateway API yang menempel ke Gateway `traefik-gateway` di namespace `traefik`, tanpa `hostnames`, jadi cocok dengan host apa pun. File yang sama membawa dua Middleware Traefik yang dipasang lewat filter `ExtensionRef`, pasangan dari limiter per subject di dalam aplikasi ([Rate limit](#rate-limit)):

- `rateLimit` — rata-rata 50 request per detik per IP, *burst* 150.
- `inFlightReq` — paling banyak 20 request yang **sedang diproses** per IP. Ini menghitung request, bukan koneksi TCP seperti `limit-connections` di nginx. `sourceCriterion.ipStrategy: {}` wajib ada: default Traefik adalah `RequestHost`, yang membuat semua client berbagi satu kuota.

Keduanya menolak dengan **429** dan body teks polos dari Traefik, bukan envelope JSON — jadi client bisa menerima dua bentuk 429: dari gateway (per IP) dan dari aplikasi (per subject, dengan `RATE_LIMITED`). Referensi `ExtensionRef` ke Middleware hanya bekerja selama provider `kubernetesCRD` Traefik menyala; Middleware yang gagal dimuat membuat route menjawab 500.

Pindah dari Ingress lama: `kubectl apply -f deploy/` tidak pernah menghapus objek yang file-nya sudah hilang, jadi Ingress `gin-boilerplate` di cluster yang sudah ada harus dihapus sendiri dengan `kubectl delete ingress gin-boilerplate`.

Deployment tidak membawa `replicas`: `hpa.yaml` yang memegang jumlahnya, dari `minReplicas: 2` sampai `maxReplicas: 6`, menjaga CPU di 70% dari request. Field `replicas` akan ditulis ulang di setiap `kubectl apply` lalu langsung digeser HPA, jadi keduanya akan berebut selama sama-sama di-apply. Utilisasi adalah persentase dari request, bukan dari node — request `250m` menempatkan ambangnya di 175 millicore, dan pod yang menganggur membaca 1%. Angka 250m berasal dari uji beban di kind: route baca memakan sekitar 2 millicore per rps, dan 120 rps ke route tulis selama 5 menit menaikkan HPA dari 2 ke 3 pod, masing-masing di 145–180m. Scale-down menunggu 300 detik (`behavior.scaleDown`), karena setiap pod butuh sampai 45 detik untuk drain. `pdb.yaml` menjaga `minAvailable: 1`, di bawah lantai HPA, supaya drain selalu bisa mengeluarkan satu pod. HPA membaca CPU lewat metrics-server; tanpa itu target-nya menampilkan `<unknown>` dan jumlahnya tetap di tempat ([Keterbatasan yang diketahui](#keterbatasan-yang-diketahui)).

`POSTGRES_MAX_OPEN_CONNECTIONS` dan `POSTGRES_MAX_IDLE_CONNECTIONS` di kedua ConfigMap sama-sama `14`. Di `maxReplicas: 6`, pool yang penuh ditambah satu koneksi migrate per pod butuh 6 × 14 + 6 = 90 koneksi, di bawah 97 yang diterima Postgres default (`max_connections` 100 dikurangi 3 slot superuser); `TestTheConnectionPoolsFitPostgresAtMaxReplicas` menjaga hitungan itu terhadap `hpa.yaml`. Idle disamakan dengan open untuk mencegah *connection churn*: dengan idle 5, satu uji beban membuka 1095 session baru.

`networkpolicy.yaml` mengisolasi pod aplikasi di kedua arah:

- *Ingress* hanya ke port `http`, dan hanya dari pod Traefik di namespace `traefik`. Port admin tidak punya aturan: probe kubelet tetap sampai karena datang dari node, dan `kubectl port-forward` ke 4040 tetap jalan, tapi pod lain tidak — termasuk Prometheus yang men-scrape lewat PodMonitor.
- *Egress* ke kube-dns di port 53, UDP dan TCP, lalu ke port 5432, 6379, 5672, 9000, 4318, dan 443 tanpa `to`: alamat dependensi di cluster sungguhan tidak diketahui manifest ini, jadi yang dibatasi hanya port-nya.

Di kind (kindnet), pod yang *ingress*-nya diisolasi tidak pernah menerima REJECT dari kube-proxy untuk Service tanpa endpoint. Koneksi ke Redis yang di-scale ke 0 menunggu sampai timeout — `nc -w 5` dari pod aplikasi butuh 5 detik — sementara pod tanpa policy ditolak dalam satu detik. Dari sisi aplikasi, dependensi yang mati terlihat seperti paket yang dibuang ([Keterbatasan yang diketahui](#keterbatasan-yang-diketahui)).

`internal/config/test/networkpolicy_manifest_test.go` membaca manifest itu sebagai YAML dan memeriksa bahwa policy memilih pod Deployment, mengisolasi kedua arah, tidak punya aturan yang membuka segalanya, hanya menyebut port container, bisa dijangkau gateway, serta membuka *egress* ke setiap dependensi yang dikonfigurasi dan ke DNS di kedua protokol.

`kind.yaml` memetakan port `80` milik node ke `4041` di host, dan melabeli node dengan `ingress-ready=true` lewat `nodes[].labels`, yang dipakai `nodeSelector` Traefik. Node image dipatok ke `kindest/node:v1.37.0` beserta digest-nya, dan cluster-nya bernama `gin-boilerplate` — nilai yang sama dengan `CLUSTER` di `make/k8s.mk`, jadi context-nya selalu `kind-gin-boilerplate`.

Cluster lokal — `kind` dan `helm` dari `go install`, `kubectl` ikut bersama Docker Desktop:

```sh
go install sigs.k8s.io/kind@v0.33.0
go install helm.sh/helm/v4/cmd/helm@v4.3.0
make cluster-up     # buat cluster, lalu metrics-server, Gateway API + Traefik, dan CRD Prometheus Operator
make image-load     # build image dengan tag yang disebut deployment.yaml, muat ke node
make local-up       # config lokal plus Postgres, Redis, dan Jaeger; tunggu sampai available
make deploy-check   # apply deploy/, tunggu rollout, jangkau aplikasi lewat gateway, buktikan pod di luar gateway ditolak
make cluster-down   # hancurkan
```

kind tidak membawa satu pun dari ketiga add-on itu, jadi `cluster-up` memasangnya lewat `metrics-install`, `gateway-install`, dan `crds-install`; versinya dipatok di `make/k8s.mk` sebagai `METRICS_SERVER_VERSION`, `GATEWAY_API_VERSION`, `TRAEFIK_CHART_VERSION`, dan `PROMETHEUS_OPERATOR_VERSION`. metrics-server di-patch dengan `--kubelet-insecure-tls`: kubelet di kind melayani sertifikat yang tidak ada di CA cluster, dan setiap scrape akan gagal dengan error x509 tanpa itu. Hanya CRD Prometheus Operator yang dipasang, bukan operator-nya — tanpa CRD, `kubectl apply -f deploy/` exit 1 pada `podmonitor.yaml` dan `prometheusrule.yaml`; dengan CRD, API server menerima kedua objek dan tidak ada yang bertindak atasnya.

`gateway-install` memasang CRD Gateway API (`standard-install.yaml`) dengan `--server-side` — CRD `httproutes` terlalu besar untuk annotation `last-applied-configuration` — lalu Traefik lewat chart Helm dengan `traefik-values.yaml`. Chart-nya membawa CRD `traefik.io`, tapi tidak membawa CRD Gateway API, jadi urutannya penting. `traefik-values.yaml` sengaja ada di root, bukan di `deploy/`: kubeconform menelusuri `deploy/` dan gagal pada file tanpa `kind`. Isinya khusus kind:

- `ports.web.hostPort: 80` dan `nodeSelector` `ingress-ready`, supaya port mapping di `kind.yaml` tidak perlu berubah.
- `gateway.listeners.web.namespacePolicy.from: All` — Gateway bawaan chart hanya menerima route dari namespace-nya sendiri.
- `updateStrategy` dengan `maxSurge: 0`: dengan hostPort di satu node, pod baru tidak bisa dijadwalkan selama pod lama masih memegang port 80, jadi default chart (`maxSurge: 1`, `maxUnavailable: 0`) membuat setiap upgrade macet.
- `service.spec.type: ClusterIP` — kunci `service.type` diabaikan chart.

Cluster sungguhan butuh values-nya sendiri; yang dibawa ke sana hanya `deploy/httproute.yaml`.

`image-load` membaca referensi image dari `deploy/deployment.yaml` dan membangun dengan nama persis itu. Tag-nya bukan `latest`, jadi `imagePullPolicy` default-nya `IfNotPresent`: kubelet menemukan image yang sudah dimuat dan tidak pernah menghubungi GHCR, dan manifest di-apply tanpa diubah.

`deploy-check` tidak memercayai 404 begitu saja. Sampai Traefik selesai memprogram HTTPRoute, ia juga menjawab 404 dengan body teks polos; hanya aplikasi yang menulis envelope JSON `NOT_FOUND`, jadi itulah yang ditunggu target ini. Setelah itu ia membuktikan arah sebaliknya: pod sementara `np-deny-check`, di luar gateway, memanggil Service yang sama dan harus berakhir dengan `download timed out`. NetworkPolicy membuang paketnya alih-alih menolaknya, jadi timeout itulah tanda penolakan; jawaban lain, termasuk 404, membuat target gagal.

Cluster sungguhan menarik dari GHCR, dan image-nya privat kecuali kamu mengubahnya, jadi butuh kredensial — cluster kind yang diisi lewat `image-load` tidak:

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

Verifikasi:

```sh
kubectl logs deploy/gin-boilerplate -c migrate      # "schema migrated" atau "schema already up to date"
kubectl port-forward deploy/gin-boilerplate 4040:4040
curl -s localhost:4040/health/ready | jq
```

Selama rollout masih berjalan, `kubectl logs deploy/...` bisa memilih pod lama yang sedang terminating — outputnya menyebut `Found N pods, using pod/...` — jadi baca log dari pod hasil rollout dengan `kubectl logs <pod> -c migrate`.

Rollback:

```sh
kubectl rollout undo deploy/gin-boilerplate
```

Migrasi tidak ikut di-rollback bersama Deployment. Init container image lama melihat skema yang lebih baru, menulis warning `schema is newer than this binary`, dan keluar 0 ([Migrasi](#migrasi)), jadi pod lama start di atas skema baru. Karena itu tulis migrasi yang backward compatible — tambahkan kolom nullable atau ber-default dulu, hapus di rilis berikutnya — supaya kode lama tetap bisa membaca dan menulis skema itu. Terukur di kind: `kubectl rollout undo` dari rilis yang membawa migrasi 3 ke rilis yang hanya membawa 1–2 menghasilkan dua pod 1/1 dengan warning itu, dan GET serta POST dari kode lama tetap dijawab 200 dan 201 di atas skema versi 3. Image yang dibangun sebelum `migrations.Apply` ada tidak punya pengecekan ini: init container-nya berhenti di `no migration found for version 3` dan pod barunya tertahan di `Init:Error`, sementara *rolling update* menjaga pod lama tetap melayani sampai `kubectl rollout undo` berikutnya.

`make manifests` memvalidasinya — kubeconform dalam mode strict terhadap skema Kubernetes 1.37.0 ditambah katalog CRD untuk PodMonitor dan PrometheusRule — dan CI juga menjalankannya. kubeconform menelusuri `deploy/` secara rekursif, jadi `deploy/local/` ikut tervalidasi. File `*.yaml.example` dialirkan lewat stdin karena kubeconform memilih file berdasarkan ekstensi; tanpa itu, kesalahan skema di template baru ketahuan saat `kubectl apply`.

### Dependensi lokal

`deploy/local/` berisi apa yang hanya dibutuhkan cluster kind: ConfigMap dan Secret dengan nilai sekali pakai, serta Deployment plus Service masing-masing untuk Postgres, Redis, Jaeger, RabbitMQ, dan MinIO, semuanya di atas `emptyDir`. Datanya hilang bersama pod, dan setiap migrasi berjalan dari skema kosong di setiap `cluster-up`.

- Setiap host di ConfigMap lokal adalah nama Service, tidak pernah IP. Alamat network Docker tidak bisa dirutekan dari node kind, dan Docker memberikan alamat baru saat restart.
- Dependensi membaca kredensial dari ConfigMap dan Secret milik aplikasi sendiri, jadi setiap nilai hanya ada di satu tempat.
- Jaeger memakai v2 (`jaegertracing/jaeger:2.21.0`), yang berbasis OTel Collector; seri v1 `all-in-one` berhenti di 1.76.0. Batas memori diatur lewat argumen `--set=extensions.jaeger_storage.backends.some_storage.memory.max_traces=10000`, dan API query v1 (`/api/traces`) sudah tidak ada — pakai `/api/v3/...`.
- MinIO memakai `pgsty/minio`, fork yang masih dirawat: repositori `minio/minio` sudah diarsipkan, image di quay.io berhenti di `RELEASE.2025-09-07`, dan Docker Hub menolak pull anonim. Env, command, dan path health-nya sama, jadi manifest dan test integration tidak perlu berubah selain nama image. Tag-nya dipatok karena fork ini rilis bulanan.
- RabbitMQ dan MinIO sudah ditulis tapi belum aktif. Kuncinya hanya ada selama `RABBITMQ_ENABLED` dan `MINIO_ENABLED` bernilai `true`; kalau di-apply sebelum itu, pod-nya tertahan di `CreateContainerConfigError`. Menyalakan salah satunya berarti mengisi seluruh grupnya, lalu menambahkan file-nya ke apply **dan** wait di `local-up`.
- `kubectl apply -f deploy/` tidak menjangkau direktori ini: `-f` pada direktori tidak rekursif. `-R` menjangkaunya, dan akan mengirim database di atas `emptyDir` bersebelahan dengan aplikasi.

Test di `internal/config/test` memuat ConfigMap dan Secret lokal lewat `config.Load`, menolak kunci yang tidak dibaca setting mana pun, mewajibkan setiap host menyebut Service di `deploy/local/`, dan memeriksa bahwa setiap dependensi membaca kunci dari objek tempat kunci itu berada.

---

## Rilis image

Workflow `image.yml` berjalan pada tag `v*`, pada setiap pull request (hanya build dan smoke test, tanpa push), dan sesuai permintaan lewat `workflow_dispatch`:

1. hanya tag: baris `Latest release:` di README ini dicocokkan dengan tag yang di-push, dan rilis berhenti kalau keduanya berbeda — tag prerelease (`v*-*`) dilewati. Baris itu bagian dari pipeline, bukan catatan
2. build `linux/amd64`, jalankan sebentar, dan pastikan binary melaporkan versi yang sama dengan tag — versi disuntikkan lewat `-ldflags -X main.version`, jadi tag yang tidak cocok tertangkap di sini
3. hanya tag: build `linux/amd64,linux/arm64` dan push ke `ghcr.io/<repo>`

Tag yang dihasilkan: `{{version}}`, `{{major}}.{{minor}}`, `pr-<n>`, dan `sha-...`.

Yang disediakan [Dockerfile](Dockerfile): `alpine:3.24` dengan `ca-certificates`, user non-root `10001`, binary statis (`CGO_ENABLED=0`, `-trimpath`, `-s -w`), dan `EXPOSE` di 4041 dan 4040. Root filesystem read-only, semua capability di-drop, dan `/tmp` sebagai satu-satunya path yang bisa ditulis bukan properti image — semuanya berasal dari `securityContext` dan volume `emptyDir` di `deploy/deployment.yaml`, jadi `docker run` biasa tidak menerapkannya.

---

## CI

| Workflow | Kapan | Yang dijalankan |
| --- | --- | --- |
| `ci.yml` (job `ci`) | push ke main, pull request | `make check`, `make test-race`, golangci-lint-action, `make docs-check`, `make manifests`, docker build (tanpa push) |
| `ci.yml` (job `integration`) | push ke main, pull request | `make test-integration` — Postgres, Redis, MinIO, dan RabbitMQ sungguhan lewat Testcontainers |
| `ci.yml` (job `cluster`) | push ke main, pull request | `make cluster-up`, `make image-load`, `make local-up`, `make deploy-check` di cluster kind yang baru; mencetak pod, log, dan event saat sebuah langkah gagal |
| `image.yml` | tag `v*`, pull request, manual | build multi-arch, smoke test versi, push ke GHCR (hanya tag) |
| `security.yml` | Senin 02:00 UTC, pull request, manual | `govulncheck ./...`, dipatok ke `govulncheck@v1.6.0` |
| `deps.yml` | tanggal 1 tiap bulan 03:00 UTC, manual | `make deps-major`, lalu satu issue per dependency yang punya versi major baru, berlabel `major-update` |

<!--
# scaffold:drop-begin
-->
Di boilerplate ini, `ci.yml` punya job keempat, `scaffold`, yang berjalan di push ke main dan pull request: `make test-scaffold`, dengan Go dari `tools/scaffold/go.mod`.
<!--
# scaffold:drop-end
-->

`make ci` menjalankan `check` → `test-race` → `lint` → `manifests` → `docs-check`. CI menjalankan pengecekan yang sama dengan tiga perbedaan: lint lewat `golangci-lint-action` alih-alih `make lint`, `docs-check` dan `manifests` bertukar tempat, dan CI lalu mem-build image tanpa push — langkah yang tidak dimiliki `make ci`.

Job `cluster` mematok `kubectl` ke v1.37.0 lewat `azure/setup-kubectl` — kubectl bawaan runner bisa tertinggal lebih dari satu versi minor dari cluster — memasang kind v0.33.0, rilis yang menjadi pemilik digest node image di `kind.yaml`, dan Helm v4.3.0 lewat `azure/setup-helm` untuk chart Traefik. Job ini menjalankan empat target yang sama dengan cluster lokal, dalam urutan yang sama.

`docs-check` membuat ulang dengan `swag init` lalu menjalankan `git diff --exit-code docs/`, jadi ia gagal setiap kali `docs/` berbeda dari hasil anotasi — dokumen OpenAPI selalu berasal dari anotasi dan tidak pernah diedit tangan.

`dependabot.yml` menaikkan tiga ekosistem setiap bulan:

- `gomod`: hanya dependency langsung; minor dan patch digabung dalam satu PR (grup `go-deps`), versi major diabaikan — itu bagian `deps.yml`.
- `github-actions`: semua action digabung dalam satu PR, termasuk versi major.
- `docker`: base image `alpine` di `Dockerfile` dan node image di `kind.yaml`, keduanya di root. `golang` diabaikan: versi Go dinaikkan manual, bersamaan di `go.mod` dan `Dockerfile`, karena CI memasang Go dari `go.mod` — `TestTheImageIsBuiltWithTheGoThatCITests` gagal kalau keduanya berbeda atau tag-nya bukan versi patch penuh. PR node image hanya mengganti baris `image:`; versi kind yang menjadi pemilik digest-nya, `kubectl` di job `cluster`, dan `KUBERNETES_VERSION` di `make/k8s.mk` harus dinaikkan bersamanya.

Sisanya manual, karena bukan manifest yang bisa dibaca Dependabot: versi tool yang ditulis di dalam langkah `run:` (`swag`, `kubeconform`, `govulncheck`), input `version:` milik `golangci-lint-action`, versi `kind`, `kubectl`, dan Helm di job `cluster`, `METRICS_SERVER_VERSION`, `GATEWAY_API_VERSION`, `TRAEFIK_CHART_VERSION`, dan `PROMETHEUS_OPERATOR_VERSION` di `make/k8s.mk`, versi `gomajor` di target `deps-major`, image di `deploy/local/` (entri `docker` hanya menunjuk ke `/`), dan daftar `go install` di [Prasyarat](#prasyarat).

<!--
# scaffold:drop-begin
-->
`tools/scaffold` juga manual: entri `gomod` hanya menunjuk ke `/`, dan `deps-major` hanya memeriksa module root, jadi dependency di `tools/scaffold/go.mod` tidak dinaikkan siapa pun. Baris `go` di sana ikut dinaikkan bersama `go.mod` root — `tools/scaffold/test/toolchain_test.go` gagal kalau keduanya berbeda.
<!--
# scaffold:drop-end
-->

`deps.yml` menjalankan `make deps-major GOMAJOR_FLAGS=-json`, lalu `.github/scripts/major-update-issues.sh` menyelaraskan issue berlabel `major-update` dengan hasilnya: membuat issue untuk dependency yang belum punya, menambah komentar saat versi major yang lebih baru muncul, dan menutup issue yang dependency-nya tidak lagi punya versi major baru. `make deps-major` menampilkan daftar yang sama di lokal.

---

## Keterbatasan yang diketahui

- *Constructor injection* tanpa container. Di *composition root*, `internal/app/modules.go`, modul didaftarkan manual sebagai nilai `router.Registrar` dan `messaging.Handler` — *self-registration* lewat `init()` datang terlalu awal: *package initialization* berjalan sebelum `main`, jadi registry akan dibangun sebelum apa pun didial. Modul yang tidak didaftarkan tetap ter-compile, tapi route-nya tidak pernah ada. Daftarkan modul di `modules.go` dalam commit yang sama dengan modulnya, dan buktikan minimal satu route-nya lewat `app.New` — pola `newApp` di `internal/app/test` — supaya modul yang lupa didaftarkan gagal di test, bukan di produksi.
- Startup *fail-fast*. Koneksi didial di `app.New` — Postgres tanpa syarat, Redis, RabbitMQ, dan MinIO hanya saat flag `*_ENABLED`-nya menyala — dan dial yang gagal menghentikan startup. Itu disengaja: pod yang tidak bisa menjangkau kebutuhannya tidak pernah masuk *rotation*, dan host atau kredensial yang salah muncul saat start, bukan pada request pertama. Gangguan di kemudian hari hanya membuat pod `NotReady` kalau yang hilang adalah Postgres; Redis, RabbitMQ, MinIO, dan `jwks` dilaporkan di `/health/ready` dengan `"optional": true` dan pod tetap di *rotation*, karena dependensi opsional yang menggagalkan readiness akan mengeluarkan semua pod sekaligus, termasuk untuk route yang tidak pernah menyentuhnya. Biarkan *rolling update* yang menahannya: pod baru yang gagal start tertahan di `CrashLoopBackOff` sementara pod lama tetap melayani — terlihat saat config yang salah di-rollout ke kind — jadi perbaiki config atau kredensialnya, lalu rollout ulang.
- Rate limiting *fail-open* sebagai default. `RATELIMIT_FAIL_MODE` tidak punya default — nilainya wajib selama limiter menyala — dan `.env.example` maupun `deploy/configmap.yaml.example` sama-sama memakai `open`. Pertukarannya adalah *graceful degradation*: gangguan di Redis tidak boleh sampai ke API, dan rate limiting di *edge* tetap berjalan *per-IP* di gateway (`deploy/httproute.yaml`). Di mode `open`, satu subject bisa mengirim request tanpa batas selama Redis tidak tersedia, dan gauge `ratelimit_degraded` satu-satunya sinyal; di mode `closed`, warning tetap ditulis sekali per transisi, tapi `response.Error` mencatat setiap 5xx, jadi gangguan yang sama menghasilkan satu baris error per request yang ditolak. Di mode `open`, request pertama setelah Redis hilang tetap tertunda sebelum diloloskan — lihat bullet berikutnya. Pantau alert `RateLimitDegraded`, yang menyala setelah `ratelimit_degraded` bernilai 1 selama 5 menit, dan pindah ke `RATELIMIT_FAIL_MODE=closed` kalau penyalahgunaan per subject lebih mahal daripada 503 selama Redis mati.
- Redis yang tidak terjangkau dibayar per request. `infra.NewRedis` memasang `DialerRetries: 1` dan `MaxRetries: 1`, dan `REDIS_DIAL_TIMEOUT` di `.env.example` serta kedua ConfigMap bernilai `500ms`, jadi satu perintah ke Redis yang membuang paket berhenti setelah dua dial — default go-redis, lima dial per percobaan dan tiga retry, menahannya melewati `HTTP_HANDLER_TIMEOUT`, yang memotongnya menjadi 504 di detik ke-18. Selama gangguan, setiap perintah Redis di sebuah request, termasuk yang dikirim rate limiter, tertunda sekitar 1 detik sampai pool mencatat `REDIS_POOL_SIZE` dial gagal; setelah itu perintah gagal dalam 10–30 ms sampai Redis kembali. Terukur di kind dengan limiter *fail-open*, semua request dijawab 200: satu client berurutan membayar 1 detik di delapan request, sedangkan 20 client bersamaan tidak membayarnya sama sekali — 20 dial pertama ditolak seketika saat pod Redis berhenti, pool menyerah saat itu juga, dan latensi tertinggi sekitar 30 ms. Saat paket dibuang sejak awal, tanpa fase ditolak, 20 client bersamaan membayar sekali sekitar 0,5 detik — 20 dial pertama habis timeout bersamaan dan pool menyerah saat itu juga — lalu sekitar 30 ms per request sampai Redis kembali. Turunkan `REDIS_DIAL_TIMEOUT` sedekat mungkin ke waktu dial yang normal di jaringanmu — batas bawahnya `10ms`, dan perintah pertama di cluster kind, termasuk dial dan handshake, selesai dalam sekitar 80 ms — karena setiap milidetik di situ dibayar dua kali oleh request selama gangguan.
- Tracing opsional; tracer provider tidak. `tracing.Setup` mendaftarkan `TracerProvider` global, sampler, dan propagator W3C apa pun konfigurasinya, dan menambahkan exporter OTLP hanya saat `TRACING_ENDPOINT` berisi nilai — *head-based sampling* tetap satu-satunya pengaturan, jadi di `TRACING_SAMPLE_RATIO=0` sampler membuang setiap trace yang dimulai service ini sementara `ParentBased` tetap mencatat trace yang datang dengan flag *sampled* menyala. Menempatkan sampler dan propagator di luar cabang itu disengaja: keputusan Drop menghapus flag *sampled* saat keluar, jadi service yang berhenti men-sample demi berhenti mengekspor akan ikut membungkam setiap service di belakangnya. Harganya adalah service yang tidak mengekspor apa pun tapi tetap mencatat apa yang diserahkan kepadanya — span yang dibangun lalu dibuang, celah di tempat kerjanya seharusnya berada dalam trace yang berlanjut di kedua sisinya. Isi `TRACING_ENDPOINT` di setiap service yang menerima trace dari service lain, dan andalkan alert `TracingDisabled` untuk menangkap pod yang melayani trafik tanpa collector.
- Span yang dibuang disimpulkan, bukan dihitung. `tracing_span_recorded_total` menghitung di `OnEnd` dan `tracing_spans_exported_total` di exporter, jadi span yang dibuang `BatchSpanProcessor` saat *queue overflow* muncul sebagai selisih di antara keduanya. SDK menyimpan kehilangan itu di counter internal dan tidak menyediakan celah untuk membacanya, itulah sebabnya angkanya berupa pengurangan, bukan metrik. Batch yang masih dalam perjalanan menggeser keduanya dengan sendirinya, jadi selisih itu berarti kehilangan hanya kalau bertahan — angka pasti butuh self-observability eksperimental dari SDK (`OTEL_GO_X_OBSERVABILITY`), dan bersamanya OTel `MeterProvider` yang tidak dimiliki service ini. Baca selisihnya lewat alert `TracingSpansDropped`, yang menyala saat lebih dari 1% span hilang selama 15 menit, jadi batch yang masih di jalan tidak terhitung sebagai kehilangan.
- Retry consumer *at-least-once*. Saat handler gagal, `Consumer` mem-publish salinan ke `<exchange>.retry`, menunggu confirm, lalu meng-ack pesan aslinya — publish lewat channel milik `Publisher`, ack lewat channel milik consumer, dan transaksi AMQP berlaku per channel, jadi tidak ada cara menjadikan keduanya satu langkah atomik. Kalau proses mati di antara keduanya, pesan asli dikirim ulang dan salinannya tetap kembali setelah jeda, jadi handler yang sama berjalan dua kali untuk satu pesan. Buat handler *idempotent*: salinan retry membawa `MessageID` yang sama, jadi catat `MessageID` yang sudah diproses dalam transaksi yang sama dengan efeknya (*idempotent consumer*), atau periksa status sebelum mengubahnya.
- Kegagalan autoscaler tanpa alert. `deploy/hpa.yaml` melakukan scaling berdasarkan CPU lewat metrics-server, dan saat metrik itu hilang HPA menyetel `ScalingActive=False` dan menahan jumlah replika di tempatnya, yang hanya terlihat di `kubectl describe hpa`. `deploy/prometheusrule.yaml` hanya membawa alert atas metrik yang diekspor service ini sendiri — kondisi HPA dibaca dari `kube_horizontalpodautoscaler_status_condition` milik kube-state-metrics, komponen cluster yang tidak dijalankan kind maupun CI, jadi alert atasnya tidak pernah bisa dibuktikan menyala di repo ini. Deployment tetap di jumlah replika terakhirnya berapa pun bebannya, dan tidak ada yang diberi tahu sampai alert itu dipasang di sisi cluster. Pasang kube-state-metrics di cluster dan tambahkan alert atas kondisi itu di rule milik cluster; sampai saat itu, periksa `kubectl describe hpa` setelah setiap perubahan pada metrics-server.
- Port admin tertutup untuk scrape. `deploy/networkpolicy.yaml` membuka *ingress* hanya ke port `http`, dan hanya dari pod Traefik — namespace dan label Prometheus berbeda di setiap cluster dan tidak ada di repo ini, jadi port `admin` tidak diberi aturan sama sekali. PodMonitor dari `deploy/podmonitor.yaml` tidak bisa men-scrape apa pun sampai aturan *ingress* ke port `admin` ditambahkan untuk Prometheus milik cluster. Tambahkan NetworkPolicy terpisah di sisi cluster yang mengizinkan pod Prometheus ke port `admin`: NetworkPolicy bersifat aditif, jadi policy kedua membuka port itu tanpa mengubah `deploy/networkpolicy.yaml`. Terukur di kind: pod dari namespace lain mendapat timeout di `:4040`, berhasil setelah policy kedua di-apply, dan tetap tertutup di port `http`.
- *Egress* dibatasi per port, bukan per tujuan. Aturan *egress* kedua di `deploy/networkpolicy.yaml` membuka 5432, 6379, 5672, 9000, 4318, dan 443 tanpa `to` — dependensi di cluster sungguhan bisa berada di luar cluster, dengan alamat yang tidak diketahui manifest ini. Pod tetap bisa menjangkau host mana pun di port-port itu. Di cluster yang alamat dependensinya diketahui, tambahkan `to` dengan `ipBlock` berisi CIDR dependensi itu ke aturan kedua.
- Jumlah replika dibatasi `max_connections`. `TestTheConnectionPoolsFitPostgresAtMaxReplicas` mengunci `maxReplicas × POSTGRES_MAX_OPEN_CONNECTIONS + maxReplicas` di bawah 97, slot yang diterima Postgres default — pool yang melewatinya membuat init container `migrate` di pod baru ditolak `too many clients` dan *crash-loop*, persis saat HPA paling butuh pod itu. Menaikkan `maxReplicas` di atas 6 membuat test itu gagal. Hitung ulang sebelum menaikkannya: turunkan `POSTGRES_MAX_OPEN_CONNECTIONS`, naikkan `max_connections`, atau pasang *connection pooler* di depan Postgres.
- Dua bentuk 429. Gateway membatasi per IP lewat Middleware Traefik di `deploy/httproute.yaml`, aplikasi membatasi per subject lewat `RateLimit` — keduanya menjaga hal berbeda, dan gateway menolak sebelum request sampai ke aplikasi. Client menerima 429 berupa envelope JSON `RATE_LIMITED` dari aplikasi, atau dari Traefik tanpa `Content-Type`, dengan body `Too Many Requests` dan `Retry-After: 1` (terukur di kind), dan harus menangani keduanya. Perlakukan setiap 429 sebagai "coba lagi nanti", hormati `Retry-After` yang dibawa keduanya, dan baca envelope hanya saat `Content-Type`-nya `application/json`.
- Dokumen API hanya untuk development. Redirect `/` dan route `/swagger/*any` didaftarkan hanya saat `ENV=development`, walaupun dokumen OpenAPI hasil generate tetap ter-compile ke binary. Pertukarannya adalah *attack surface* yang lebih kecil: spec itu mendaftar setiap route, parameter, dan skema. Di luar development, spec tidak bisa dibuka dari service yang berjalan. Ambil kontraknya dari `docs/swagger.json` di repo, atau jalankan service secara lokal dengan `ENV=development` dan buka `http://localhost:4041/`.
- Database dibuat di luar aplikasi. `infra.NewPostgres` mendial database `POSTGRES_NAME` yang harus sudah ada, dan `./server migrate` maupun `make migrate-up` hanya membuat tabel di dalamnya — berbeda dengan `infra.NewMinio`, yang membuat bucket-nya sendiri saat belum ada, dan `messaging.Topology`, yang mendeklarasikan exchange dan queue setiap kali connect. Membuat database butuh hak `CREATEDB` atau superuser di Postgres yang dipakai bersama banyak service, dan user aplikasi sengaja hanya memegang database miliknya sendiri. Service baru gagal start sampai database dan user-nya dibuat tangan, dan database itu tetap menerima koneksi dari user service lain — tabelnya tidak terbaca, tapi CONNECT-nya lolos — sampai hak `CONNECT` milik `PUBLIC` dicabut (terukur di stack infra bersama). Di repo infrastructure, jalankan `make db-pg-<svc>` lalu `make user-pg name=<user> pass=<pass> db=<svc>`, cabut akses publiknya sebagai superuser dengan `REVOKE CONNECT ON DATABASE "<svc>" FROM PUBLIC`, isi `POSTGRES_USER`, `POSTGRES_PASSWORD`, dan `POSTGRES_NAME` di `.env`, lalu jalankan `make migrate-up`.


<!-- gunakan go doc packagename untuk lihat dokumentasi -->
