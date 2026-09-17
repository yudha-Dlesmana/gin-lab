.PHONY: manifests cluster-up metrics-install ingress-install cluster-down

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform
CLUSTER := gin-boilerplate
METRICS_SERVER_VERSION := v0.9.0
METRICS_SERVER_MANIFEST := https://github.com/kubernetes-sigs/metrics-server/releases/download/$(METRICS_SERVER_VERSION)/components.yaml
INGRESS_NGINX_VERSION := controller-v1.15.1
INGRESS_NGINX_MANIFEST := https://raw.githubusercontent.com/kubernetes/ingress-nginx/$(INGRESS_NGINX_VERSION)/deploy/static/provider/kind/deploy.yaml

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

cluster-down:		## Delete the local kind cluster
					kind delete cluster --name $(CLUSTER)

