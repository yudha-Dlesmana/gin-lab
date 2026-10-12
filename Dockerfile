FROM --platform=$BUILDPLATFORM golang:1.27.2-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
  -ldflags="-s -w -X main.version=${VERSION}" \
  -o /out/server ./cmd/server

FROM alpine:3.24 AS runtime
RUN apk add --no-cache ca-certificates \
  && adduser -D -u 10001 app
USER 10001:10001
COPY --from=build /out/server /server
EXPOSE 4041 4040
ENTRYPOINT ["/server"]
