.PHONY: manifests

KUBERNETES_VERSION := 1.36.1

manifests:	## Validate deploy/ against the Kubernetes schemas
			kubeconform \
				-strict \
				-summary \
				-kubernetes-version $() \
				-cache $(HOME)/.cache/kubeconform \
				deploy/
