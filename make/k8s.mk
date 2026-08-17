.PHONY: manifests

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform

manifests:	## Validate deploy/ against the Kubernetes schemas
			@mkdir -p $(KUBECONFORM_CACHE)
			kubeconform \
				-strict \
				-summary \
				-kubernetes-version $(KUBERNETES_VERSION) \
				-cache $(KUBECONFORM_CACHE) \
				-schema-location default \
				-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
				deploy/
