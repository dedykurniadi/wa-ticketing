# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S app \
 && adduser -S -G app app \
 && mkdir -p /data/media \
 && chown -R app:app /data

WORKDIR /app
COPY --from=builder /out/server /app/server
RUN chown app:app /app/server

USER app

ENV APP_PORT=8080 \
    APP_ENV=prod \
    APP_TIMEZONE=Asia/Jakarta \
    MEDIA_DIR=/data/media

EXPOSE 8080
VOLUME ["/data/media"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${APP_PORT:-8080}/healthz" >/dev/null || exit 1

ENTRYPOINT ["/app/server"]
