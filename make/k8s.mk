.PHONY: manifests cluster-up metrics-install gateway-install crds-install image-load local-up deploy-check cluster-down

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform
CLUSTER := gin-boilerplate
METRICS_SERVER_VERSION := v0.9.0
METRICS_SERVER_MANIFEST := https://github.com/kubernetes-sigs/metrics-server/releases/download/$(METRICS_SERVER_VERSION)/components.yaml
GATEWAY_API_VERSION := v1.6.2
GATEWAY_API_MANIFEST := https://github.com/kubernetes-sigs/gateway-api/releases/download/$(GATEWAY_API_VERSION)/standard-install.yaml
TRAEFIK_CHART_VERSION := 41.6.1
PROMETHEUS_OPERATOR_VERSION := v0.94.0
PROMETHEUS_OPERATOR_CRDS := https://github.com/prometheus-operator/prometheus-operator/releases/download/$(PROMETHEUS_OPERATOR_VERSION)/stripped-down-crds.yaml
DEPLOY_IMAGE = $(shell awk '$$1=="image:" {print $$2; exit}' deploy/deployment.yaml)


KUBECONFORM = kubeconform \
			-strict -summary \
			-kubernetes-version $(KUBERNETES_VERSION) \
			-cache $(KUBECONFORM_CACHE) \
			-schema-location default \
			-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

manifests:			## Validate deploy/ against the Kubernetes schemas
					@mkdir -p $(KUBECONFORM_CACHE)
					$(KUBECONFORM) deploy/
					@# kubeconform picks files by extension, so the *.yaml.example templates
					@# are skipped even when named explicitly. They are what an operator
					@# copies, and a schema error in them surfaces only after kubectl apply,
					@# so feed each one through stdin.
					@for f in deploy/*.yaml.example; do \
						printf '%-32s ' "$$f"; \
						$(KUBECONFORM) - < "$$f" || exit 1; \
					done

cluster-up: 		## Create the local kind cluster and install metrics-server, the gateway, and the Prometheus Operator CRDs
					kind create cluster --name $(CLUSTER) --config kind.yaml
					$(MAKE) metrics-install
					$(MAKE) gateway-install
					$(MAKE) crds-install

metrics-install:	## Install metrics-server into the local cluster and wait for it
					kubectl --context kind-$(CLUSTER) apply -f $(METRICS_SERVER_MANIFEST)
					@# kind's kubelets serve with self-signed certificates that are not in the
					@# cluster CA, so metrics-server refuses every scrape with an x509 error and
					@# each node reports unavailable. The flag is the standard kind workaround.
					kubectl --context kind-$(CLUSTER) patch deployment metrics-server -n kube-system \
							--type=json \
							-p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
					kubectl --context kind-$(CLUSTER) wait --namespace kube-system \
							 --for=condition=available deployment/metrics-server \
							 --timeout=120s

gateway-install:	## Install the Gateway API CRDs and Traefik into the local cluster and wait for it
					kubectl --context kind-$(CLUSTER) apply --server-side -f $(GATEWAY_API_MANIFEST)
					kubectl --context kind-$(CLUSTER) wait --for=condition=established --timeout=60s \
						crd/gatewayclasses.gateway.networking.k8s.io \
						crd/gateways.gateway.networking.k8s.io \
						crd/httproutes.gateway.networking.k8s.io
					helm upgrade --install traefik traefik --repo https://traefik.github.io/charts \
						--version $(TRAEFIK_CHART_VERSION) --kube-context kind-$(CLUSTER) \
						--namespace traefik --create-namespace -f traefik-values.yaml
					kubectl --context kind-$(CLUSTER) rollout status deploy/traefik -n traefik --timeout=120s


crds-install: 		## Install the prometheus Operator CRDs, PodMonitor and PrometheusRule apply
					kubectl --context kind-$(CLUSTER) apply -f $(PROMETHEUS_OPERATOR_CRDS)
					kubectl --context kind-$(CLUSTER) wait --for=condition=established --timeout=60s \
										crd/podmonitors.monitoring.coreos.com crd/prometheusrules.monitoring.coreos.com

image-load:			## Build the image under the tag deploy/ names and load it into the local cluster
					docker build --build-arg VERSION=$(TAG) -t $(DEPLOY_IMAGE) .
					kind load docker-image $(DEPLOY_IMAGE) --name $(CLUSTER)

local-up:			## Apply the local config and dependencies and wait until they are ready
					kubectl --context kind-$(CLUSTER) apply -f deploy/local/configmap.yaml \
										-f deploy/local/secret.yaml
					kubectl --context kind-$(CLUSTER) apply -f deploy/local/postgres.yaml \
										-f deploy/local/redis.yaml \
										-f deploy/local/jaeger.yaml
					kubectl --context kind-$(CLUSTER) wait --for=condition=available --timeout=180s \
										deploy/postgres deploy/redis deploy/jaeger

deploy-check:		## Apply deploy/, wait for the rollout, and reach the service through the gateway
					kubectl --context kind-$(CLUSTER) apply -f deploy/
					kubectl --context kind-$(CLUSTER) rollout status deploy/gin-boilerplate --timeout=180s
					@# Traefik answers 404 itself until it has loaded the HTTPRoute, so a 404
					@# alone proves nothing. Only the application writes the JSON envelope.
					@for i in $$(seq 1 30); do \
						if curl -s --max-time 3 localhost:4041/api/v1/deploy-check | grep -q '"code":"NOT_FOUND"'; then \
							echo "reached the application through the gateway"; exit 0; \
						fi; \
						sleep 2; \
					done; \
					echo "the application never answered through the gateway" >&2; exit 1
										@kubectl --context kind-$(CLUSTER) delete pod np-deny-check --ignore-not-found >/dev/null
					@out=$$(kubectl --context kind-$(CLUSTER) run np-deny-check --image=$(DEPLOY_IMAGE) \
							--restart=Never --rm -i --quiet --command -- \
							wget -q -T 3 -O /dev/null http://gin-boilerplate:4041/api/v1/deploy-check 2>&1); \
					case "$$out" in \
						*"download timed out"*) echo "a pod outside the gateway was refused" ;; \
						*) echo "a pod outside the gateway was not refused: $$out" >&2; exit 1 ;; \
					esac



cluster-down:		## Delete the local kind cluster
					kind delete cluster --name $(CLUSTER)

