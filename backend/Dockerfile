# TransitLog API image. The same image runs locally (docker-compose.local.yml)
# and on AWS; only environment variables differ.

FROM golang:1.26.2-alpine AS build
WORKDIR /src
# Dependencies first, so code changes don't invalidate the module cache layer.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

# Distroless: no shell or package manager, runs as non-root, and includes
# CA certificates for HTTPS to S3 and the Claude API.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /api
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=3 CMD ["/api", "healthcheck"]
ENTRYPOINT ["/api"]
