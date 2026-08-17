.PHONY: ci

ci:	## Run every check CI runs, in the same order
	$(MAKE) check
	$(MAKE) test-race
	$(MAKE) lint
	$(MAKE) manifests
	$(MAKE) docs-check
