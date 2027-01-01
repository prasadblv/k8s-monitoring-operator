# syntax=docker/dockerfile:1
# Multi-stage build producing a minimal, non-root, read-only-compatible image.
# Release builds (U15) pin both base images and the output image by digest.
FROM golang:1.26 AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY api ./api
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=0.1.0-alpha.1
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/manager ./cmd/manager

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="operator-core" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.description="Monitoring platform operator core (U1)"
COPY --from=builder /out/manager /manager
USER 65532:65532
EXPOSE 8443 8444
ENTRYPOINT ["/manager"]
