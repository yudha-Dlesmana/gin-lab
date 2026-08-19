# Gin Boilerplate

Titik awal untuk service HTTP baru di Go. Selesai artinya: clone repo ini, tulis satu modul
bisnis, lalu deploy ke Kubernetes **tanpa perlu menulis infrastruktur sendiri**.

Semua yang ada di bawah ini sudah jalan dan diuji. Modul contoh `internal/example` sudah
dihapus, jadi `/api/v1` sekarang kosong dan Swagger tidak punya satu path pun sampai modul
pertamamu mendaftar. Yang tersisa semuanya infrastruktur.

`migrations/000001_create_example_table` sengaja ditinggal: `//go:embed *.sql` menolak compile
kalau direktorinya kosong, dan tabel `examples` yang dibuatnya justru berguna untuk membuktikan
init container migrasi benar-benar jalan di cluster. Menggantinya nanti: tulis migrasi pertamamu
dulu, hapus `000001` setelahnya — jangan terbalik.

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
| HTTP client keluar: retry sadar-deadline, circuit breaker, propagasi trace | `internal/httpclient` |
| Postgres (GORM), Redis, MinIO, seam transaksi | `internal/infra` |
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
make ci         # check + test-race + lint + manifests + docs-check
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
dan metrics — writer lewat `middleware.Timeout`, dua sisanya lewat `reqctx.TimedOut`, karena
`gctx.Writer.Status()` masih menyebut apa yang handler *coba* tulis.

Handler yang menjawab setelah `504` terlanjur terkirim tetap dicatat: satu baris akses (WARN,
`status=504`) dan satu baris `request failed` (ERROR, sebab aslinya). Response tidak bisa
membawa sebab itu — writer-nya sudah habis — jadi log ERROR itulah satu-satunya tempat sebabnya
selamat. Keduanya dijahit oleh `request_id` yang sama, dan id itu juga ada di header
`X-Request-Id` yang diterima klien.

---

## Menulis modul baru

1. Buat paket di `internal/<nama>` berisi `handler.go`, `service.go`, `repository.go`,
   `route.go`, `dto.go`, `model.go`. Bentuk yang dulu dicontohkan `internal/example` masih bisa
   dibaca lewat `git show 5ae4129:internal/example/service.go` dan tetangganya.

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

9. Repository **tidak pernah** menyentuh `r.db` langsung. Ambil koneksinya lewat satu accessor:

   ```go
   func (r *Repository) conn(ctx context.Context) *gorm.DB {
       return infra.Conn(ctx, r.db)
   }
   ```

   Bacanya: kalau ctx sedang membawa transaksi, pakai itu; kalau tidak, pakai pool. Repository
   tidak perlu tahu siapa yang membukanya, dan signature-nya tidak berubah.

**Seam transaksi.** `infra.Tx.Run` menjalankan sebuah closure di dalam satu transaksi dan
menitipkan transaksi itu di context, jadi repository di dalam closure otomatis ikut — asal
memakai accessor di poin 9. Service mendeklarasikan kebutuhannya sebagai interface sendiri,
sama seperti `repository` dan `cacheStore`:

```go
type txRunner interface {
    Run(ctx context.Context, fn func(context.Context) error) error
}
```

`infra.NewTx(c.gorm)` belum dipasang di `modules.go` — sengaja, sampai ada use-case yang
benar-benar menulis ke dua tabel. Pemasangannya nanti tidak mengubah satu pun signature yang
sudah ada.

**Aturan efek samping, dan ini yang paling sering salah:** invalidasi cache, upload MinIO, dan
panggilan HTTP keluar **tidak pernah** dijalankan di dalam closure transaksi. Yang bisa ditunda
jalan setelah `Run` mengembalikan `nil`; yang tidak bisa ditunda butuh kompensasi eksplisit saat
gagal. Transaksi database tidak bisa membatalkan object yang sudah telanjur diunggah.

Yang belum ada: test yang membuktikan rollback benar-benar membatalkan tulisan. Itu butuh
Postgres sungguhan, jadi tempatnya di integration test — tulis bersama penulisan dua-tabel
pertamamu.

---

## Konfigurasi

Satu key konfigurasi hidup di empat tempat, dan parity antar-tempat itu dijaga test:

| Tempat | Dijaga oleh |
|---|---|
| `internal/config/config.go` (default + struct + tag validasi + rule antar-bagian) | — |
| `.env.example` | `TestEveryConfigKeyIsInEnvExample`, `TestEnvExampleHasNoKeyNobodyReads` |
| `deploy/configmap.yaml` | `TestEveryConfigKeyReachesTheCluster` |
| `deploy/secret.yaml.example` (khusus kredensial) | — |

Tambah key baru tanpa menambahkannya di semua tempat = test merah.

Parity saja tidak cukup: ketiga test itu menanyakan *apakah key-nya ada di semua tempat*, tidak
pernah *apakah masih ada yang membacanya*. `TestEverySectionOfConfigIsReadSomewhere` menutup sisi
itu — tiap section `Config` harus disebut oleh minimal satu file `.go` non-test di luar
`internal/config`. Kalau kamu menghapus modul yang memakainya, section-nya jadi merah alih-alih
diam-diam ikut terbawa selamanya. Batasnya: dia menangkap section yang mati **seluruhnya**, bukan
satu key mati di dalam section yang masih hidup.

Satu section boleh sengaja belum punya pembaca, dan itu harus dinyatakan: `Outbound` ada di map
`unwired` di test yang sama, dengan alasannya tertulis — `internal/httpclient` sudah siap tapi
belum punya pemanggil sampai ada modul yang melakukan panggilan keluar. Test yang sama juga
merah kalau section yang di-`unwired` ternyata mulai dibaca, supaya pengecualian tidak
hidup lebih lama dari alasannya.

Validasi bukan cuma per-field, tapi antar-field — service menolak start, bukan berjalan dengan
konfigurasi yang tidak masuk akal:

- `HTTP_READ_HEADER_TIMEOUT` ≤ `HTTP_READ_TIMEOUT` ≤ `HTTP_WRITE_TIMEOUT`
- `HTTP_HANDLER_TIMEOUT` < `HTTP_WRITE_TIMEOUT`
- Worst-case retry outbound (`OUTBOUND_MAX_ATTEMPTS` × `OUTBOUND_TIMEOUT` + total backoff) <
  `HTTP_HANDLER_TIMEOUT` — satu-satunya aturan yang menyeberang antar-bagian, jadi dia hidup
  sebagai struct-level rule di `internal/config`, bukan sebagai tag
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
| `MINIO_BUCKET` | Bucket dibuat sendiri saat start kalau belum ada, jadi kredensial MinIO butuh izin `MakeBucket` — atau siapkan bucket-nya lebih dulu |
| `REDIS_READ_TIMEOUT`, `REDIS_WRITE_TIMEOUT` | Default `200ms`. Redis yang lambat melewati batas ini membuat rate limiter fail-open, bukan menahan request |
| `TRUSTED_PROXIES` | CIDR pod ingress. **Kosong = `ClientIP()` mengembalikan IP pod ingress**, sehingga rate limit per-IP jadi satu ember untuk semua orang |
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
kubectl apply -f deploy/podmonitor.yaml       # hanya kalau Prometheus Operator terpasang
kubectl apply -f deploy/prometheusrule.yaml   # idem — alert rule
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

Metrik aplikasi di luar bawaan Go/proses:

| Metrik | Isi |
|---|---|
| `http_request_duration_seconds{method,path,status}` | Latensi request; `path` adalah route template, `unmatched` untuk yang tidak cocok |
| `http_requests_in_flight` | Request yang sedang dilayani |
| `ratelimit_decisions_total{result}` | `allow`, `deny`, `error`, `canceled` — keempat series sudah ada di angka `0` sejak start, jadi `rate()` tidak pernah "no data" |
| `ratelimit_degraded` | `1` selama limiter fail-open |
| `app_feature_enabled{feature}` | `auth`, `ratelimit`, `tracing` — `1` kalau middleware-nya benar-benar terpasang (`tracing` beda, lihat bawah) |
| `tracing_spans_exported_total{result}` | `ok` / `error`, dihitung **per span**, bukan per batch |

`canceled` sengaja dipisah dari `error`: klien yang memutus koneksi membuat `Allow` gagal juga,
dan menghitungnya sebagai outage berarti alert menyala karena klien, bukan karena Redis.

`app_feature_enabled` membaca **hasil wiring**, bukan isi config: nilainya diambil dari
`verifier != nil` dan `limiter != nil` — objek yang sama yang diserahkan ke router. Jadi
`AUTH_ENABLED=true` yang gagal berubah jadi middleware tetap terbaca `0`.

`feature="tracing"` beda sendiri: dia membaca flag config, jadi artinya "otelgin terpasang",
bukan "span sampai collector". Yang menjawab pertanyaan kedua adalah
`tracing_spans_exported_total` — exporter dibungkus `measuredExporter`, jadi setiap batch yang
ditolak collector terhitung. Dua metrik, dua pertanyaan berbeda; jangan pakai yang satu untuk
menyimpulkan yang lain.

#### Alert

`deploy/prometheusrule.yaml` berisi tujuh rule. Yang perlu dimengerti sebelum dipakai:

- **Gauge itu per-pod.** Semua `expr` di sana bekerja per-pod (`== 0`, `== 1`, `by (pod)`),
  jadi satu pod yang menyimpang tetap menyalakan alert. Jangan menggantinya dengan `avg()`.
- **`RateLimitNotCounting`** adalah satu-satunya rule yang menggabungkan tiga sinyal: limiter
  mengaku terpasang, decision counter diam, tapi trafik publik jalan. Ini yang menangkap
  limiter yang hilang tanpa satu pun error — keadaan yang tidak terlihat di log mana pun.
  Bisa begitu karena `middleware.RateLimit` terpasang engine-wide, jadi setiap request yang
  masuk histogram juga wajib menambah satu decision.
- **`AuthDisabled` severity `critical`, `TracingDisabled` cuma `info`.** Jaraknya disengaja:
  yang pertama berarti service melayani tanpa autentikasi, yang terakhir cuma buta.
- **`RateLimitDegraded` tidak sama dengan `RateLimitErrorRate`.** Yang pertama menyala saat
  Redis benar-benar tak terjangkau; yang kedua menangkap Redis yang hidup tapi sering
  meleset dari `REDIS_READ_TIMEOUT` — degradasi yang tidak pernah memicu gauge.
- **`TracingExportFailing` tidak menangkap semua span yang hilang.** Dia menghitung batch yang
  ditolak collector. Span yang dibuang `BatchSpanProcessor` karena antreannya penuh tidak pernah
  sampai ke exporter, dan SDK cuma mencatatnya lewat log Debug internal — bukan lewat
  `otel.SetErrorHandler` yang dipasang di `internal/tracing`. Beban tinggi bisa kehilangan span
  dengan error rate tetap nol.

  Ini kapasitas, bukan kerusakan: antrean default 2048 span, batch 512, export tiap 5s.
  Membuang span berarti laju span melampaui throughput export secara berkelanjutan, dan
  obatnya satu baris config — turunkan `TRACING_SAMPLE_RATIO`, atau naikkan antrean lewat
  `sdktrace.WithMaxQueueSize`. Kalau bolongnya hilang, memang antrean.

  Jangan menulis pembungkus `SpanProcessor` untuk mengukurnya: drop terjadi *di dalam*
  `OnEnd` milik BSP, setelah pembungkus menyerahkan span, jadi yang bisa dihitung cuma selisih
  masuk-minus-keluar — dan selisih itu memuat span yang masih antre, persis di saat lonjakan
  ketika angkanya paling dibutuhkan. Kalau angka aslinya benar-benar diperlukan, SDK sudah
  punya: set `OTEL_GO_X_OBSERVABILITY=true` dan
  `otel.sdk.processor.span.processed{error.type="queue_full"}` plus
  `otel.sdk.processor.span.queue.size` muncul sendiri. Syaratnya sebuah MeterProvider — dan
  project ini belum punya satu pun, jadi menyalakan env var saja tidak menghasilkan apa-apa.
  Fitur ini masih experimental; pakai untuk diagnosis sementara, bukan sebagai dependensi tetap.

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

- **Seam transaksi ada, tapi belum terpasang.** `infra.Tx`/`infra.Conn` sudah jadi dan diuji,
  tapi `infra.NewTx` belum dipanggil dari `modules.go` dan belum ada test yang membuktikan
  rollback-nya. Lihat bagian modul baru.
- **Budget outbound sempit.** `OUTBOUND_TIMEOUT` berlaku per percobaan, jadi default 3 × 5s +
  backoff ≈ 15,3s berhadapan dengan `HTTP_HANDLER_TIMEOUT` 18s — sisa kurang dari 3 detik.
  Menaikkan salah satu key outbound melewati batas itu membuat service menolak start (lihat
  Konfigurasi), bukan berjalan lalu menghasilkan `504` yang tidak bisa dijelaskan.
  Retry juga berhenti sendiri saat sisa deadline tidak cukup untuk satu percobaan lagi, jadi
  klien menerima `503` dengan sebab downstream-nya alih-alih `504` kosong — termasuk ketika
  `Retry-After` downstream (dihormati sampai 30s) lebih panjang dari sisa waktu. Yang dihitung
  saat start cuma sisi keluar: waktu handler sebelum dan sesudah panggilan (query DB,
  serialisasi) tidak ikut dihitung, jadi sisa ~2,7s itu jatah semua kerja lain.
- **Retry hanya untuk method idempoten** (GET, HEAD, PUT, DELETE, OPTIONS). Breaker trip pada
  kegagalan berturut-turut, dan breaker yang terbuka tidak di-retry.
- **Rate limiter fail-open.** Redis mati = request diteruskan, bukan ditolak — limiter itu
  proteksi, bukan correctness, jadi Redis tidak boleh menjatuhkan service. Sekarang keadaan
  itu terlihat: `ratelimit_degraded` naik ke `1` sekali per outage (bukan per request) dan
  turun saat `Allow` pertama berhasil lagi, ditemani satu `rate limiter unavailable` dan satu
  `rate limiter recovered`. Gauge-nya **per-pod** — alert-nya sudah ada di
  `deploy/prometheusrule.yaml` dan sengaja tidak memakai `avg()`.
- **Streaming/SSE tidak didukung** karena `http.TimeoutHandler` membuffer response.
- **Swagger hanya di `ENV=development`.**

---

## CI

| Workflow | Isi |
|---|---|
| `ci.yml` | build, vet, race, lint, docs-check, kubeconform, build image, integration test |
| `image.yml` | build multi-arch, smoke test versi, push ke GHCR saat tag `v*` |
| `security.yml` | govulncheck tiap Senin dan tiap PR |
