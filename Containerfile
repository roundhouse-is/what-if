# syntax=docker/dockerfile:1

FROM docker.io/library/golang:1.27-alpine AS builder

ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown
ARG TARGETOS=linux
ARG TARGETARCH

WORKDIR /src

RUN apk add --no-cache ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY skills/ ./skills/

RUN GOARCH="${TARGETARCH:-$(go env GOARCH)}" CGO_ENABLED=0 GOOS="${TARGETOS}" \
    go build -trimpath \
    -ldflags="-s -w -X github.com/roundhouse-is/what-if/internal/version.Version=${VERSION} -X github.com/roundhouse-is/what-if/internal/version.Commit=${COMMIT} -X github.com/roundhouse-is/what-if/internal/version.Date=${DATE}" \
    -o /out/what-if ./cmd/what-if && \
    mkdir -p /out/tmp && chmod 1777 /out/tmp

FROM docker.io/library/alpine:3.24 AS omni

ARG VERSION=dev

LABEL org.opencontainers.image.title="what-if-omni" \
      org.opencontainers.image.description="Omni-modal what-if MCP server with ffmpeg audio normalization" \
      org.opencontainers.image.source="https://github.com/roundhouse-is/what-if" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}"

RUN apk add --no-cache ca-certificates tzdata ffmpeg

COPY --from=builder /out/what-if /what-if

USER 65532:65532
EXPOSE 8790

ENTRYPOINT ["/what-if"]
CMD ["serve", "--listen", "0.0.0.0:8790"]

FROM scratch AS runtime

ARG VERSION=dev

LABEL org.opencontainers.image.title="what-if" \
      org.opencontainers.image.description="Lightweight static scratch image for what-if decision MCP server" \
      org.opencontainers.image.source="https://github.com/roundhouse-is/what-if" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}"

COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=builder --chown=65532:65532 /out/tmp /tmp
COPY --from=builder /out/what-if /what-if

USER 65532:65532
EXPOSE 8790

ENTRYPOINT ["/what-if"]
CMD ["serve", "--listen", "0.0.0.0:8790"]
