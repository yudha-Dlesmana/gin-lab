.PHONY: image image-run image-shell image-stop

IMAGE := gin-boilerplate
TAG ?= $(shell git describe --always --dirty)
NETWORK := infrastructure
STOP_GRACE := 35

image:			## Build the container image
				docker build --build-arg VERSION=$(TAG) -t $(IMAGE):$(TAG) .

image-run:		## Run the image on the shared infra network
				docker run --rm --name $(IMAGE) \
					-p $(PORT):$(PORT) \
					-p 127.0.0.1:$(ADMIN_PORT):$(ADMIN_PORT) \
					--network $(NETWORK) \
					--env-file .env \
					--env-file .env.docker \
					$(IMAGE):$(TAG)

image-shell:	## Open a shell inside the image
				docker run --rm -it --entrypoint sh $(IMAGE):$(TAG)

image-stop:		## Stop the container with SIGTERM and let it drain
				docker stop -t $(STOP_GRACE) $(IMAGE)
