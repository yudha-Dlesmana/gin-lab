.PHONY: manifests cluster-up metrics-install ingress-install crds-install image-load local-up deploy-check cluster-down

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform
CLUSTER := gin-boilerplate
METRICS_SERVER_VERSION := v0.9.0
METRICS_SERVER_MANIFEST := https://github.com/kubernetes-sigs/metrics-server/releases/download/$(METRICS_SERVER_VERSION)/components.yaml
INGRESS_NGINX_VERSION := controller-v1.15.1
INGRESS_NGINX_MANIFEST := https://raw.githubusercontent.com/kubernetes/ingress-nginx/$(INGRESS_NGINX_VERSION)/deploy/static/provider/kind/deploy.yaml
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

cluster-up: 		## Create the local kind cluster and install ingress-nginx
					kind create cluster --name $(CLUSTER) --config kind.yaml
					$(MAKE) metrics-install
					$(MAKE) ingress-install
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

ingress-install:	## Install ingress-nginx into the local cluster and wait for it
					kubectl --context kind-$(CLUSTER) apply -f $(INGRESS_NGINX_MANIFEST)
					kubectl --context kind-$(CLUSTER) wait --namespace ingress-nginx \
							 --for=condition=ready pod \
							 --selector=app.kubernetes.io/component=controller \
							 --timeout=90s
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

deploy-check:		## Apply deploy/, wait for the rollout, and reach the service throught the ingress
					kubectl --context kind-$(CLUSTER) apply -f deploy/
					kubectl --context kind-$(CLUSTER) rollout status deploy/gin-boilerplate --timeout=180s
					@# ingress-nginx answers 404 from its default backend until it has programmed
					@# the Ingress, so a 404 alone proves nothing. Only the application writes the
					@# JSON envelope.
					@for i in $$(seq 1 30); do \
						if curl -s --max-time 3 localhost:4041/api/v1/deploy-check | grep -q '"code":"NOT_FOUND"'; then \
							echo "reached the application through the ingress"; exit 0; \
						fi; \
						sleep 2; \
					done; \
					echo "the application never answered through the ingress" >&2; exit 1


cluster-down:		## Delete the local kind cluster
					kind delete cluster --name $(CLUSTER)

