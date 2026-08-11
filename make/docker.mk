.PHONY: image image-run image-shell image-stop

IMAGE := gin-boilerplate
TAG ?= $(shell git describe --always --dirty)
NETWORK := infra_infra
STOP_GRACE := 35

image:			## Build the container image
				docker build --build-arg VERSION=$(TAG) -t $(IMAGE):$(TAG) .

image-run:		## Run the image on the shared infra network
				docker run --rm --name $(IMAGE) \
					-p $(PORT):$(PORT) \
					-p 127.0.0.1:$(ADMIN_PORT):$(ADMIN_PORT) \
					--network $(NETWORK) \
					--env-file .env \
					-e POSTGRES_HOST=postgres -e POSTGRES_PORT=5432 \
					-e REDIS_HOST=redis -e REDIS_PORT=6379 \
					-e MINIO_ENDPOINT=minio:9000 \
					-e TRACING_ENDPOINT=http://jaeger:4318 \
					$(IMAGE):$(TAG)

image-shell:	## Open a shell inside the image
				docker run --rm -it --entrypoint sh $(IMAGE):$(TAG)

image-stop:		## Stop the container with SIGTERM and let it drain
				docker stop -t $(STOP_GRACE) $(IMAGE)
