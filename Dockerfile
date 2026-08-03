# BUILDER
FROM golang:1.25-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
  -ldflags="-s -w -X main.version=${VERSION}" \
  -o /out/server ./cmd/server

# RUNNER
FROM alpine:3.21
RUN apk add --no-cache ca-certificates \
  && adduser -D -u 10001 app
USER 10001:10001
COPY --from=build /out/server /server
EXPOSE 4000 4001
ENTRYPOINT ["/server"]