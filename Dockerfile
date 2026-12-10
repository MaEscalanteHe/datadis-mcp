# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder
WORKDIR /build
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.serverVersion=$VERSION" -o /datadis-mcp .

# Static binary: distroless adds only CA certificates, for Datadis and
# claude.ai, and a non-root user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /datadis-mcp /datadis-mcp
# Listening beyond loopback needs MCP_PUBLIC_URL and MCP_OWNER_PASSWORD.
ENV MCP_ADDR=0.0.0.0:8080
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/datadis-mcp"]
