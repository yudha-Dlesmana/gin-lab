.PHONY: manifests cluster-up ingress-install cluster-down

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform
CLUSTER := gin-boilerplate
INGRESS_NGINX_VERSION := controller-v1.15.1
INGRESS_NGINX_MANIFEST := https://raw.githubusercontent.com/kubernetes/ingress-nginx/$(INGRESS_NGINX_VERSION)/deploy/static/provider/kind/deploy.yaml

KUBECONFORM = kubeconform \
			-strict \
			-summary \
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
					$(MAKE) ingress-install

ingress-install:	## Install ingress-nginx into the local cluster and wait for it
					kubectl --context kind-$(CLUSTER) apply -f $(INGRESS_NGINX_MANIFEST)
					kubectl --context kind-$(CLUSTER) wait --namespace ingress-nginx \
							 --for=condition=ready pod \
							 --selector=app.kubernetes.io/component=controller \
							 --timeout=90s

cluster-down:		## Delete the local kind cluster
					kind delete cluster --name $(CLUSTER)

