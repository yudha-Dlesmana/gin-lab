# Gin Boilerplate

Titik awal untuk service HTTP baru di Go. Selesai artinya: clone repo ini, hapus
`internal/example`, tulis satu modul bisnis, lalu deploy ke Kubernetes **tanpa perlu menulis
infrastruktur sendiri**.

Semua yang ada di bawah ini sudah jalan dan diuji. `internal/example` adalah contoh yang
memang untuk dihapus — dia ada supaya konvensinya terbaca, bukan karena dibutuhkan.

---

## Isi

| Bagian | Di mana |
|---|---|
| Konfigurasi env + validasi | `internal/config` |
| Routing modular, trusted proxies | `internal/http/router` |
| Middleware: request ID, logger, recovery, timeout, max body, auth, rate limit | `internal/http/middleware` |
| Error model tunggal → status HTTP | `internal/apperror` |
| Envelope response + pagination | `internal/http/response` |
| Auth JWT via JWKS | `internal/auth` |
| Rate limit Redis | `internal/http/middleware/ratelimit.go` |
| HTTP client keluar: retry, circuit breaker, propagasi trace | `internal/httpclient` |
| Postgres (GORM), Redis, MinIO | `internal/infra` |
| Health check `/health/live` + `/health/ready` | `internal/health` |
| Metrics Prometheus | `internal/metrics` |
| Tracing OpenTelemetry (OTLP HTTP) | `internal/tracing` |
| pprof di port admin | `internal/profiling` |
| Migrasi SQL ter-embed di binary | `migrations` |
| Manifest Kubernetes | `deploy/` |

---

## Dua port

| Port | Isi | Boleh diakses publik |
|---|---|---|
| `4000` (`PORT`) | API `/api/v1/...`, Swagger (hanya `ENV=development`) | Ya |
| `4001` (`ADMIN_PORT`) | `/health/live`, `/health/ready`, `/metrics`, `/debug/pprof` | **Tidak** |

Port admin sengaja tidak masuk `Service` — dijaga oleh
`TestTheServiceNeverExposesTheAdminPort`. Prometheus mengambilnya lewat `PodMonitor`
(scrape level pod), bukan lewat Service.

---

## Menjalankan di lokal

### Prasyarat

Go 1.26+ dan Docker. Tool CLI dipasang lewat `go install` (versi disamakan dengan CI di
`.github/workflows/ci.yml` — kalau beda, `make docs-check` bisa gagal di CI padahal lolos di
lokal):

```bash
go install github.com/air-verse/air@latest
go install github.com/swaggo/swag/cmd/swag@v1.16.4
go install -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate@v4.19.1
go install github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2
```

### Langkah

```bash
cp .env.example .env
```

Isi yang kosong: `POSTGRES_USER`, `POSTGRES_PASSWORD`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`.
Port dependency di `.env.example` (`4432`, `4379`, `4900`) mengarah ke stack infra bersama,
bukan port default Postgres/Redis/MinIO — sesuaikan kalau punyamu beda.

```bash
make migrate-up DB_URL="postgres://user:pass@localhost:4432/boilerplate?sslmode=disable"
make dev
```

`make dev` menjalankan air: `make docs` dulu, build, lalu restart tiap file `.go` atau `.env`
berubah. Swagger UI di <http://localhost:4000/swagger/index.html> — hanya muncul saat
`ENV=development`.

### Perintah lain

```bash
make            # daftar semua target
make check      # go build + go vet
make test       # unit test
make test-race  # dengan race detector
make lint       # golangci-lint (18 linter)
make docs       # regenerate docs/ dari anotasi swag
make manifests  # validasi deploy/ dengan kubeconform
make ci         # semua yang dijalankan CI, urutan sama
```

Integration test butuh Docker (testcontainers menyalakan Postgres, Redis, MinIO sungguhan):

```bash
make test-integration
```

---

## Alur satu request

```
MaxBody  →  Timeout  →  RequestID  →  otelgin  →  Logger  →  Metrics  →  Recovery  →  Auth  →  RateLimit  →  handler
```

Urutannya sengaja:

- **MaxBody paling luar** — body kelebihan batas ditolak sebelum apa pun membacanya.
- **Timeout di luar gin** — pakai `http.TimeoutHandler`, jadi handler yang macet tetap
  menghasilkan response. Konsekuensinya seluruh response dibuffer di memori: streaming dan
  SSE tidak mungkin lewat jalur ini.
- **Recovery sebelum Auth** — panic di dalam verifier atau limiter ikut tertangkap.
- **Auth sebelum RateLimit** — kuota dihitung per `sub` kalau token valid, jatuh ke IP kalau
  tidak. Lihat `middleware.SubjectOrIP`.

Timeout menghasilkan `504`, dan angka itu dilaporkan konsisten di tiga tempat: writer, log,
dan metrics.

---

## Menulis modul baru

1. Buat paket di `internal/<nama>` berisi `handler.go`, `service.go`, `repository.go`,
   `route.go`, `dto.go`, `model.go`. Tiru bentuk `internal/example`.

2. Handler wajib memenuhi `router.Registrar`:

   ```go
   func (h *Handler) Prefix() string { return "/orders" }
   func (h *Handler) RegisterRoutes(g *gin.RouterGroup) { ... }
   ```

   Prefix kembar di-`panic` saat boot, bukan didiamkan.

3. Route yang boleh tanpa token dideklarasikan lewat `router.PublicRouter`:

   ```go
   func (h *Handler) PublicRoutes() []string {
       return []string{http.MethodGet + " " + h.Prefix()}
   }
   ```

   Kalau path yang didaftarkan tidak cocok dengan route mana pun, proses `panic` saat start —
   supaya route publik tidak pernah salah ketik lalu diam-diam jadi terproteksi (atau
   sebaliknya).

4. Daftarkan di `internal/app/modules.go`, bagian `api` (port publik) atau `admin`.

5. Error: kembalikan `apperror` dari service, jangan status HTTP.
   `apperror.NotFound/Conflict/Validation/Unauthorized/Internal/...` — pemetaan ke status ada
   di `internal/apperror/apperror.go`. `Details` untuk yang boleh dilihat klien, `cause` untuk
   yang hanya masuk log. Response 5xx dicatat di satu titik saja: `response.Error`.

6. Response: `response.OK/Created/NoContent/Paginated`. Semua terbungkus `{"data": ...}`,
   error jadi `{"error": {"code","message","details","request_id"}}`.

7. Validasi request pakai tag `binding:"..."`; pesannya diterjemahkan di `internal/http/bind`.

8. Migrasi:

   ```bash
   make migrate-create name=create_orders_table
   ```

   File `.sql` ter-embed ke binary lewat `migrations/embed.go`.

**Catatan sebelum modul pertama:** belum ada seam transaksi. GORM membungkus tiap statement
tulis dalam transaksi sendiri, tapi tidak ada mekanisme untuk membuat dua repository atomik
dalam satu use-case — itu harus kamu putuskan sendiri.

---

## Konfigurasi

Satu key konfigurasi hidup di empat tempat, dan ketiganya dijaga test:

| Tempat | Dijaga oleh |
|---|---|
| `internal/config/config.go` (default + struct + tag validasi) | — |
| `.env.example` | `TestEveryConfigKeyIsInEnvExample`, `TestEnvExampleHasNoKeyNobodyReads` |
| `deploy/configmap.yaml` | `TestEveryConfigKeyReachesTheCluster` |
| `deploy/secret.yaml.example` (khusus kredensial) | — |

Tambah key baru tanpa menambahkannya di semua tempat = test merah.

Validasi bukan cuma per-field, tapi antar-field — service menolak start, bukan berjalan dengan
konfigurasi yang tidak masuk akal:

- `HTTP_READ_HEADER_TIMEOUT` ≤ `HTTP_READ_TIMEOUT` ≤ `HTTP_WRITE_TIMEOUT`
- `HTTP_HANDLER_TIMEOUT` < `HTTP_WRITE_TIMEOUT`
- `SHUTDOWN_DRAIN_DELAY` ≤ `SHUTDOWN_TIMEOUT`
- `POSTGRES_MAX_IDLE_CONNECTIONS` ≤ `POSTGRES_MAX_OPEN_CONNECTIONS`
- `ADMIN_PORT` ≠ `PORT`
- `TRUSTED_PROXIES` harus CIDR, dan `0.0.0.0/0` ditolak
- `AUTH_*` wajib terisi kalau `AUTH_ENABLED=true`

Password dan secret bertipe `config.Secret`: mencetaknya menghasilkan `[REDACTED]`, termasuk
lewat `%v`, `%#v`, dan JSON.

**Jebakan:** viper memperlakukan env var kosong sebagai tidak diset, jadi `POSTGRES_HOST: ""`
di ConfigMap akan jatuh ke default `localhost` — pod tetap Ready sambil bicara dengan dirinya
sendiri. Isi nilainya, jangan dikosongkan, kecuali memang disengaja seperti `TRUSTED_PROXIES`.

---

## Deployment

### 1. Sebelum apa pun — sunting `deploy/configmap.yaml`

| Key | Yang harus dipastikan |
|---|---|
| `POSTGRES_HOST`, `REDIS_HOST`, `MINIO_ENDPOINT` | Nama Service yang benar di namespace tujuan |
| `POSTGRES_SSL_MODE` | `require` atau lebih ketat kalau DB di luar cluster |
| `TRUSTED_PROXIES` | CIDR pod ingress. **Kosong = `ClientIP()` mengembalikan IP pod ingress**, sehingga rate limit per-IP jadi satu ember untuk semua orang |
| `DOWNSTREAMS_EXAMPLE_URL` | Ganti/hapus bersama modul example |
| `TRACING_ENDPOINT` | Collector OTLP HTTP yang sebenarnya; kalau tidak ada, set `TRACING_ENABLED=false` |
| `AUTH_JWKS_URL`, `AUTH_ISSUER`, `AUTH_AUDIENCE` | Wajib kalau `AUTH_ENABLED=true` — kalau salah, pod gagal start (dan itu memang disengaja) |
| `RATELIMIT_RPS`, `RATELIMIT_BURST` | Baru berlaku kalau `RATELIMIT_ENABLED=true` |

Cari CIDR ingress:

```bash
kubectl get pods -n ingress-nginx -o wide
```

### 2. Secret

```bash
cp deploy/secret.yaml.example deploy/secret.yaml   # sudah di .gitignore
```

Isi `POSTGRES_USER`, `POSTGRES_PASSWORD`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`,
`REDIS_PASSWORD`, lalu:

```bash
kubectl apply -f deploy/secret.yaml
```

### 3. Kredensial pull GHCR

`deployment.yaml` merujuk `imagePullSecrets: ghcr`. Buat dulu, kalau tidak pod berhenti di
`ImagePullBackOff`:

```bash
kubectl create secret docker-registry ghcr \
  --docker-server=ghcr.io \
  --docker-username=<user-github> \
  --docker-password=<personal-access-token>
```

### 4. Image

Push tag `v*` — workflow `image.yml` build `linux/amd64` + `linux/arm64` lalu push ke
`ghcr.io/<owner>/<repo>`:

```bash
git tag v0.2.0
git push origin v0.2.0
```

Lalu ganti tag image **di dua tempat** di `deploy/deployment.yaml`: init container `migrate`
dan container `server`. Keduanya harus sama — dijaga
`TestTheMigrationInitContainerRunsTheSameImage`.

### 5. Apply

```bash
kubectl apply -f deploy/configmap.yaml
kubectl apply -f deploy/deployment.yaml -f deploy/service.yaml -f deploy/pdb.yaml
kubectl apply -f deploy/podmonitor.yaml    # hanya kalau Prometheus Operator terpasang
```

Migrasi jalan sendiri: init container `migrate` menjalankan `/server migrate` sebelum server
menyala. Dua replica aman jalan bersamaan — golang-migrate memakai advisory lock Postgres.

### 6. Verifikasi

```bash
kubectl rollout status deploy/gin-boilerplate
kubectl logs deploy/gin-boilerplate -c migrate      # "schema migrated" atau "already up to date"
kubectl logs deploy/gin-boilerplate -f
```

Probe dari dalam cluster (port admin tidak terjangkau dari luar):

```bash
kubectl port-forward deploy/gin-boilerplate 4001:4001
curl -s localhost:4001/health/ready | jq
curl -s localhost:4001/metrics | head
```

`/health/ready` mengembalikan status tiap dependency beserta latensinya. `503` berarti ada
yang `down` — bacanya di field `checks`.

### 7. Rollback

```bash
kubectl rollout undo deploy/gin-boilerplate
```

**Skema database tidak ikut mundur.** `kubectl rollout undo` hanya mengembalikan image.
Kalau migrasi terakhir merusak, turunkan manual:

```bash
make migrate-down DB_URL="postgres://user:pass@host:5432/db?sslmode=require"
```

Karena itu, tulis migrasi yang kompatibel mundur (tambah kolom nullable dulu, hapus kolom di
rilis berikutnya) supaya rollback image saja selalu cukup.

### Yang terjadi saat pod dimatikan

1. SIGTERM diterima.
2. `/health/ready` langsung membalas `draining` → kube-proxy mencabut endpoint.
3. Tunggu `SHUTDOWN_DRAIN_DELAY` (5s) — request yang sudah terlanjur dirutekan tetap dilayani.
4. `server.Shutdown` menunggu request in-flight, batas `SHUTDOWN_TIMEOUT` (30s).
5. Koneksi ditutup terbalik dari urutan pembukaannya.

Total 35s, di bawah `terminationGracePeriodSeconds: 45` — dijaga
`TestGracePeriodOutlastsTheDrain`. Kalau kamu menaikkan drain atau timeout, naikkan juga grace
period-nya.

---

## Yang belum ada di `deploy/`

Bukan bug, tapi harus kamu sadari sebelum dipakai serius:

- **NetworkPolicy** — port `4001` berisi pprof dan metrics, dan pod mana pun di namespace bisa
  menghubunginya langsung lewat IP pod. Ini yang membuat pengisian `TRUSTED_PROXIES` di atas
  jadi wajib, bukan opsional.
- **Ingress** — tidak disertakan karena bentuknya beda tiap cluster.
- **HPA** — tidak ada. `resources.limits.cpu` juga sengaja dikosongkan (limit CPU menyebabkan
  throttling pada beban burst); memory tetap dibatasi.
- **ServiceAccount khusus** — pod memakai SA default, tapi `automountServiceAccountToken:
  false` sudah diset.

---

## Batas yang diketahui

- **Tidak ada seam transaksi** (lihat bagian modul baru).
- **Budget outbound sempit.** `OUTBOUND_TIMEOUT` berlaku per percobaan, jadi default 3 × 5s +
  backoff ≈ 15,3s berhadapan dengan `HTTP_HANDLER_TIMEOUT` 18s — sisa kurang dari 3 detik.
  Menaikkan salah satu key outbound melewati batas itu, dan gejalanya `504` di sisi masuk
  tanpa error apa pun di sisi keluar. Header `Retry-After` dari downstream (dihormati sampai
  30s) bisa melampaui budget sendirian.
- **Retry hanya untuk method idempoten** (GET, HEAD, PUT, DELETE, OPTIONS). Breaker trip pada
  kegagalan berturut-turut, dan breaker yang terbuka tidak di-retry.
- **Rate limiter fail-open.** Redis mati = request diteruskan, dicatat sekali sebagai
  `rate limiter unavailable`.
- **Streaming/SSE tidak didukung** karena `http.TimeoutHandler` membuffer response.
- **Swagger hanya di `ENV=development`.**

---

## CI

| Workflow | Isi |
|---|---|
| `ci.yml` | build, vet, race, lint, docs-check, kubeconform, build image, integration test |
| `image.yml` | build multi-arch, smoke test versi, push ke GHCR saat tag `v*` |
| `security.yml` | govulncheck tiap Senin dan tiap PR |
