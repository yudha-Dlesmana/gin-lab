.PHONY: manifests

KUBERNETES_VERSION := 1.36.1
KUBECONFORM_CACHE := $(HOME)/.cache/kubeconform

KUBECONFORM = kubeconform \
			-strict \
			-summary \
			-kubernetes-version $(KUBERNETES_VERSION) \
			-cache $(KUBECONFORM_CACHE) \
			-schema-location default \
			-schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/main/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json'

manifests:	## Validate deploy/ against the Kubernetes schemas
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
