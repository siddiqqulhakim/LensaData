# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

# Cache module downloads first.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# Build all three entry points as static binaries.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/worker ./cmd/worker \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate

# --- runtime ---
FROM alpine:3.24 AS runtime
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata && adduser -D -H -u 10001 appuser
WORKDIR /app
COPY --from=builder /out/api /app/api
COPY --from=builder /out/worker /app/worker
COPY --from=builder /out/migrate /app/migrate
COPY db/migrations /app/migrations
RUN mkdir -p /data/uploads && chown -R appuser:appuser /data
USER appuser
EXPOSE 8080

# --- test stage (used by `make test-backend`) ---
FROM golang:1.26-alpine AS test
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
CMD ["go", "test", "-count=1", "./..."]

FROM runtime AS api
CMD ["/app/api"]

FROM runtime AS worker
CMD ["/app/worker"]

FROM runtime AS migrate
CMD ["/app/migrate"]
