# Post-deployment

What the repository cannot know until it is running in a real cluster, and what fails
quietly if nobody checked. Written to be read once before the first apply, and again during
the first incident.

## Before the first apply

**1. `deploy/configmap.yaml` will be rejected as it stands.**

```yaml
  AUTH_JWKS_URL:
  AUTH_ISSUER:
  AUTH_AUDIENCE:
```

A YAML key with no value is `null`, and `ConfigMap.data` is `map[string]string`. `kubectl
apply` refuses the whole file:

```
ValidationError(ConfigMap.data.AUTH_JWKS_URL): invalid type for
io.k8s.api.core.v1.ConfigMap.data: got "null", expected "string"
```

They need to be `""`. This is the first apply, so nothing else in here matters until it is
fixed.

The manifest test in `internal/config/manifest_test.go` does not catch this, and cannot:
yaml.v3 decodes a null into a `map[string]string` as `""` without complaint, so key parity
passes. Only kubectl's schema validation sees it.

**2. The Secret is created, not applied.** `deploy/secret.yaml.example` is a reference for
which keys exist — it is not a template to fill in and commit:

```sh
kubectl create secret generic gin-boilerplate \
  --from-literal=POSTGRES_USER=... \
  --from-literal=POSTGRES_PASSWORD=... \
  --from-literal=MINIO_ACCESS_KEY=... \
  --from-literal=MINIO_SECRET_KEY=...
```

Four of the five keys have no default and startup validation rejects an empty value:
`POSTGRES_USER`, `POSTGRES_PASSWORD`, `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`.
`REDIS_PASSWORD` may be omitted. `deploy/secret.yaml` is gitignored precisely so that a
filled-in copy cannot be committed by reflex; the intent is that it never exists at all.

**3. The image tag.** `deploy/deployment.yaml` pins `0.1.0` in two places — the init
container and the server. They must move together, or the schema and the code that reads it
come from different builds.

**4. The image pull secret.** The Deployment expects a secret named `ghcr` in the namespace.
GHCR packages are private by default, so without it the pods sit in `ImagePullBackOff` with
a 401 that reads like a missing tag.

## Applying

```sh
kubectl apply -f deploy/configmap.yaml            # Secret already created, see above
kubectl apply -f deploy/service.yaml -f deploy/deployment.yaml -f deploy/pdb.yaml
kubectl rollout status deploy/gin-boilerplate
kubectl apply -f deploy/podmonitor.yaml           # needs the Prometheus Operator, see Metrics
```

**Do not reach for `kubectl apply -f deploy/`.** The directory now holds `podmonitor.yaml`,
whose CRD is not part of Kubernetes, so on a cluster without the Prometheus Operator the
apply is expected to fail and take the manifests you did want down with it. *Expected, not
verified* — no cluster has seen this file yet. Check it the first time and correct this line.

ConfigMap and Secret first: `envFrom` is resolved at pod creation, so a pod that starts
before they exist fails with `CreateContainerConfigError` rather than waiting.

Changing the ConfigMap later does **not** restart anything — `envFrom` values are baked into
the container environment at creation. Every config change needs
`kubectl rollout restart deploy/gin-boilerplate`. This is the single most common way a
config change appears to do nothing.

## Verify, in this order

```sh
kubectl logs deploy/gin-boilerplate -c migrate          # "schema migrated" or "already up to date"
kubectl logs deploy/gin-boilerplate | head -3           # "listening", with the version you deployed
kubectl port-forward deploy/gin-boilerplate 4001:4001
curl -s localhost:4001/health/ready | jq                # every check "up"
curl -s localhost:4001/metrics | head
```

The first log line carries `service` and `version` on it. If `version` reads `dev`, the
image was built outside CI and `-ldflags` never ran — the tag in the manifest is then not
evidence of anything.

Then, through the Service, confirm the public listener does **not** serve
`/swagger/index.html`. It is mounted only when `ENV=development`. If Swagger answers in
production, `ENV` is wrong, and gin is also in debug mode.

## The timings, and why they are what they are

```
SIGTERM
  -> health.Drain()                readiness flips to "draining", 503
  -> SHUTDOWN_DRAIN_DELAY   5s     kube-proxy removes the endpoint; in-flight work continues
  -> server.Shutdown        <=25s  remainder of SHUTDOWN_TIMEOUT
  -> closers                       tracing flush, redis, postgres, outbound idle conns
SHUTDOWN_TIMEOUT           30s
terminationGracePeriodSeconds 45s
```

The drain delay exists because endpoint removal is not synchronous: without it, the pod
stops accepting connections while some node's iptables still points at it, and the caller
sees a connection refused instead of a clean 503. Five seconds is the slack for that
propagation.

Keep `terminationGracePeriodSeconds` comfortably above `SHUTDOWN_TIMEOUT`. If they cross,
SIGKILL lands mid-shutdown: traces in the batch exporter are lost and Postgres connections
are left for the server to time out.

**Startup has a hard 10-second budget** for connecting to Postgres, Redis and MinIO —
`startupCtx` in `main.run`. A cold managed database that takes longer produces a pod that
exits with `init app: connect postgres: ...` and a CrashLoopBackOff, not a pod that waits.
That is intentional, but during a database failover it is what you will see.

The startup probe allows 15 × 2s = 30s after that. The init container's migration is not
covered by any of it — a long migration delays the pod, never fails it.

## Trusted proxies

`TRUSTED_PROXIES` is empty, which is correct while nothing sits in front of the Service:
gin trusts nobody and `ClientIP()` returns the real TCP peer.

The moment an ingress is in front this inverts. Every request then arrives from the ingress
pod address, and if the limiter is on, **every anonymous caller shares one bucket** — one
client can exhaust the limit for everyone.

Take the value from the cluster, not from documentation:

```sh
kubectl get pods -n ingress-nginx -o wide     # the pod network is what to trust
```

Trust that CIDR — the ingress controller's pod range — not the Service address. Validation
rejects `0.0.0.0/0` and `::/0`, so the tempting shortcut is not available. A malformed CIDR
stops startup rather than being silently ignored, and gin's own failure mode on a bad list
is to trust everyone, which is why `router.New` propagates the error instead of discarding
it.

Verify afterwards with a forged header from outside:

```sh
curl -H 'X-Forwarded-For: 1.2.3.4' https://<host>/api/v1/examples
```

The `ip` field in that request's log line must not be `1.2.3.4` unless the header genuinely
came through a trusted hop.

## Turning auth on

`AUTH_ENABLED=true` needs `AUTH_ISSUER`, `AUTH_AUDIENCE`, `AUTH_JWKS_URL` and
`AUTH_ALGORITHMS` from whichever provider you chose.

**Read one real token's payload rather than the provider's documentation.** Decode the
`iss` and `aud` claims from a token the provider actually issued and copy those strings
exactly. The most likely first failure is an `iss` that differs by a trailing slash;
providers are inconsistent about it and the docs are frequently wrong.

The rollout, because a wrong value locks out every caller at once:

1. Set the keys with `AUTH_ENABLED=false` still. Restart. Nothing changes yet.
2. Flip `AUTH_ENABLED=true` with `LOG_LEVEL=debug`. Restart.
3. Send one real token. On a 401, read the `token rejected` line — it carries the actual
   verification error and the route. The response body never will.
4. Return `LOG_LEVEL` to `info`. Restart.

Note that step 3's log line is the only diagnostic that exists, and at `info` it is not
written. That is deliberate: a token-scanning attack would otherwise write a line per
request, which costs money and buries real signal.

Two consequences to expect:

- A pod will not become ready until it has fetched a non-empty JWK set. If the provider is
  unreachable at rollout, the deployment stalls at the startup probe instead of serving
  401s. That is the intended behaviour.
- While the provider is down, verification returns 503 `UNAVAILABLE`, not 401. Alerts keyed
  on 401 will not fire for a provider outage; alerts keyed on 5xx will.

Token lifetime is set at the provider, not here. Short `exp` plus refresh tokens. A `jti`
denylist in Redis is only worth building if immediate revocation is genuinely required —
until then, expiry is the revocation mechanism.

Swagger UI cannot send a bearer token: the `@securityDefinitions` annotation in
`cmd/server/main.go` is incomplete, so the generated spec has no security scheme and no
Authorize button. Use curl until that is fixed.

## Turning the limiter on

Start deliberately high. A limit set too low is invisible in the logs — those requests were
served a 429, which is a successful response, not an error — and surfaces first as a support
ticket.

Watch the histogram by status before believing a number:

```promql
sum by (path) (rate(http_request_duration_seconds_count{status="429"}[5m]))
```

The bucket lives in Redis, so the limit is per service, not per pod. Doubling the replica
count does not double the ceiling.

**The limiter fails open.** If Redis becomes unreachable, requests are served unlimited and
a single Warn is written — `rate limiter unavailable, failing open` — followed by
`rate limiter recovered` when it comes back. Alert on that pair. It is the only signal that
the limit silently stopped existing, and both lines are once-per-transition, not
once-per-request.

## The outbound timeout budget

`OUTBOUND_TIMEOUT` is a per-attempt deadline, and `OUTBOUND_MAX_ATTEMPTS` multiplies it. At
the defaults — 5s, three attempts, 100ms base backoff with jitter — a downstream that hangs
consumes roughly 15.3s before the call gives up.

`HTTP_HANDLER_TIMEOUT` is 18s. So the inbound request survives that worst case, but with
under three seconds of slack, and every one of those seconds is a connection held open on
this side. Raising `OUTBOUND_MAX_ATTEMPTS` to 4 or `OUTBOUND_TIMEOUT` to 6s crosses the
line, and the symptom is a 504 on the inbound side with no error at all on the outbound —
the handler was killed before its downstream call returned.

If a downstream needs a longer timeout, lower the attempt count in the same edit.

A `Retry-After` from the downstream overrides the backoff and is honoured up to 30s, which
can blow the budget on its own. That is a deliberate concession to a downstream that knows
its own recovery time better than we do, but it is worth knowing it exists when one slow
call turns into a 504.

## Metrics

**A fresh pod reports absent, not zero.** `http_request_duration_seconds` is a labelled
vector, and no series exists for a label combination until a request produces it. An
error-rate alert written as a plain ratio has no numerator on a pod that has not yet served
a 5xx, and the expression yields nothing rather than 0 — which reads as "no data", not
"healthy". Write the numerator with a fallback:

```promql
(sum(rate(http_request_duration_seconds_count{status=~"5.."}[5m])) or vector(0))
/ sum(rate(http_request_duration_seconds_count[5m]))
```

Confirm this against the real deployment before trusting the first alert you write. It is
the one thing in this file that cannot be checked from the repository.

**The admin port is not in the Service, and scraping goes through `deploy/podmonitor.yaml`.**
`deploy/service.yaml` exposes 4000 only, so `/metrics` on 4001 is reachable through the pod
IP but not through the Service. A PodMonitor targets pods directly, which is the only option
that leaves that decision intact — the rejected alternatives were pod annotations (a scrape
convention nothing validates, and one that kube-prometheus-stack ignores by default) and a
second Service exposing 4001, which would also slip past
`TestTheServiceNeverExposesTheAdminPort`, since that test reads `service.yaml` alone.

It requires the Prometheus Operator. Without the CRD, `kubectl apply` fails outright with
`no matches for kind "PodMonitor"`, and the fallback is pod annotations.

Two invariants are already locked from the repository —
`TestThePodMonitorSelectsTheDeploymentsPods` and
`TestThePodMonitorScrapesTheAdminPortByName` — because kubeconform cannot see either.
Measured 2026-08-17: a typo in the selector and a typo in the port name both pass `-strict`,
since every string is schema-valid. Note that `make manifests` needs two `-schema-location`
flags to validate a CRD at all; naming one location drops the default rather than adding to it.

**Nothing below this line has been run.** `deploy/podmonitor.yaml` has never met a cluster —
as of 2026-08-17 it is validated by kubeconform and by the two Go tests, and that is all. The
sequence and the failure modes are what to expect, not what was observed; correct them the
first time they meet a real Prometheus.

**What the repository cannot check, and the order to check it in:**

```sh
kubectl get crd podmonitors.monitoring.coreos.com     # operator present at all?
kubectl apply -f deploy/podmonitor.yaml
kubectl get podmonitor gin-boilerplate -o yaml        # fields survived the round trip?

kubectl get prometheus -A -o custom-columns=\
'NS:.metadata.namespace,NAME:.metadata.name,PM_SEL:.spec.podMonitorSelector,NS_SEL:.spec.podMonitorNamespaceSelector'
```

That last one is where an accepted PodMonitor still yields no targets, and it fails silently
both ways. If `podMonitorSelector` carries `matchLabels`, this PodMonitor must carry those
labels too — kube-prometheus-stack usually keys on `release: <helm-release>`. If
`podMonitorNamespaceSelector` is empty, Prometheus **only searches its own namespace**, so a
PodMonitor deployed beside the service is never seen.

Then confirm the target itself:

```sh
kubectl port-forward -n <ns> svc/<prometheus> 9090:9090
curl -s localhost:9090/api/v1/targets \
  | jq '.data.activeTargets[] | select(.labels.job | test("gin-boilerplate")) | {health, scrapeUrl}'
```

`scrapeUrl` must end in `:4001/metrics`. Prove metrics landed with
`http_requests_in_flight` — a gauge registered at startup, so it appears immediately at 0 —
and **not** with `http_request_duration_seconds`, which by the rule above does not exist
until the first request. Measuring the scrape with the histogram makes a healthy target read
as a broken one.

None of this needs the target cluster to rehearse: a local Prometheus scraping
`host.docker.internal:4001` against `make dev` proves the metrics are scrapeable and lets you
write the first alert. What it cannot prove is the operator wiring above, because those
selectors are specific to whichever Prometheus install you end up with.

`path` is the route template, never the raw URL, and unmatched requests all collapse into
`unmatched`. A scanner hitting random paths cannot explode cardinality.

## Profiling in the cluster

pprof is on the admin listener, so it is never exposed through the Service:

```sh
kubectl port-forward pod/<pod> 4001:4001
go tool pprof http://localhost:4001/debug/pprof/heap
go tool pprof http://localhost:4001/debug/pprof/profile?seconds=30
```

The 30-second CPU profile survives `HTTP_WRITE_TIMEOUT=20s` — the runtime extends the write
deadline through `http.NewResponseController` for exactly this. No config change needed.

Block and mutex profiles are **off**: with the rate at 0 the endpoint still answers 200 with
a valid profile containing zero samples. Reading that as "no contention" is the trap the two
env keys exist to prevent. To measure contention, set `PPROF_BLOCK_PROFILE_RATE` or
`PPROF_MUTEX_PROFILE_FRACTION`, restart, take the profile, then set them back — both cost
runtime overhead on every relevant operation and neither belongs on permanently.

## Migrations

The init container runs `/server migrate` on every pod start, including every replica of a
rollout. golang-migrate takes a Postgres advisory lock, so concurrent replicas serialise
rather than corrupt — but the second pod blocks until the first finishes. On a long
migration this shows as pods stuck in `Init:0/1`, which is waiting, not failing.

There is no automatic rollback. `down` migrations exist but are only reachable from the CLI:

```sh
kubectl run migrate-down --rm -it --restart=Never \
  --image=ghcr.io/yudha-dlesmana/gin-boilerplate:<tag> \
  --overrides='{"spec":{"containers":[{"name":"migrate-down","image":"...","command":["sh"]}]}}'
```

In practice: run `migrate` from a workstation with `make migrate-down DB_URL=...` against a
port-forwarded database. Do it before rolling the image back, not after — the old code
against the new schema is the failure mode you are trying to avoid.

A failed migration leaves the schema table **dirty**, and every later run refuses to start
until it is cleared with `migrate force <version>`. The pod will CrashLoopBackOff on the
init container with `Dirty database version` until someone does. Decide who that is before
it happens at 3am.

## Gaps in `deploy/`, on purpose or otherwise

None of these block a working deployment. All of them matter once something goes wrong.

- **No NetworkPolicy, and this is the one that is a problem now rather than later.** The
  admin port carries pprof and metrics with no authentication of their own, and while it is
  not exposed through the Service, any pod in the namespace can reach it on the pod IP —
  `/debug/pprof/heap` hands over whatever happens to be in memory. Two things make it worth
  planning rather than writing blind. Its ingress rule for 4001 depends on where Prometheus
  runs, which the PodMonitor decision settles only once there is a real install. And it
  cannot be rehearsed on a default kind cluster: kindnet does not enforce NetworkPolicy at
  all, so a policy applies cleanly, does nothing, and reads as a pass — the same shape of
  false confidence as a PDB selector that matches no pods. Testing one needs kind created
  with `--disable-default-cni` and Calico or Cilium installed. Beware also that a
  default-deny ingress rule can cut kubelet's probe traffic, which arrives from the node
  rather than from a pod, and whether that is exempt is CNI-specific. *Both of those last
  two are from the documentation, not measured here — confirm before relying on either.*
- **No HorizontalPodAutoscaler and no CPU limit** — only a memory limit. That is a defensible
  choice (CPU limits cause throttling latency), but it means replica count is manual. Note
  the arithmetic before scaling: `POSTGRES_MAX_OPEN_CONNECTIONS` is 25 per pod, so two
  replicas can hold 50 connections and four replicas reach 100 — the stock Postgres
  `max_connections`, some of which is reserved for superusers. The two numbers live in
  different files and nothing adds them up for you.
- **No Ingress.** Nothing external reaches the Service until one exists — and adding one is
  what makes the `TRUSTED_PROXIES` section above mandatory rather than optional.

## Failure modes worth knowing before they happen

**Readiness is all-or-nothing across three dependencies.** `/health/ready` fails if
Postgres, Redis or MinIO fails, and a failing readiness pulls the pod out of the Service.
So a MinIO outage takes the entire API dark, even though only the avatar upload path needs
MinIO. If that trade is wrong for your service, the checker list in `app.buildModules` is
where to change it — but note that the alternative, staying ready while broken, means
serving 500s instead of failing over.

**The example module calls itself.** `DOWNSTREAMS_EXAMPLE_URL` points at the service's own
Service address, so every `GET /examples/:id` fans out to a `GET /examples` on a sibling
pod. It exists to demonstrate the outbound client, tracing propagation and the breaker, and
it is real traffic that counts against the rate limit. Deleting `internal/example` is the
intended first act on a fresh clone; this is one of the reasons.

**A 499 in the logs is a client that went away**, not a bug. `CANCELED` maps to 499, which
no client ever sees, since by definition nobody is listening.

**5xx is logged exactly once**, by `response.Error`. If you see the same error twice,
something started logging where it should have returned.
