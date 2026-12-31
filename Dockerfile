# syntax=docker/dockerfile:1
# GoFlix/Dockerfile
FROM golang:1.27-alpine AS builder
RUN apk add --no-cache ca-certificates git
WORKDIR /app
COPY go.mod go.sum ./
# Cache Go modules between builds (host-level BuildKit cache).
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o app -ldflags "-s -w" ./cmd/server

FROM alpine:latest
# ffmpeg reads film details and converts what a TV or a phone cannot play.
RUN apk add --no-cache ca-certificates ffmpeg
WORKDIR /app
COPY --from=builder /app/app .
RUN mkdir -p /app/data
EXPOSE 8081
ENTRYPOINT ["./app"]
