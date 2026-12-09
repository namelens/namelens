# syntax=docker/dockerfile:1.7
# Multi-stage Debian/glibc image for namelens (CGO + -tags sysprims_shared).
# Targets:
#   - runtime (default): lean non-root namelens server image
#   - fly-tailscale:     extends runtime-base with tailscale/tailscaled for private tailnet-only Fly.io hosting

FROM golang:1.26.11-bookworm AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

RUN set -eu; \
    mkdir -p /out; \
    CGO_ENABLED=1 go build -tags sysprims_shared \
        -ldflags="-X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE} -s -w" \
        -trimpath \
        -o /out/namelens \
        ./cmd/namelens; \
    SYSPRIMS_DIR="$(go list -m -f '{{.Dir}}' github.com/3leaps/sysprims/bindings/go/sysprims)"; \
    ARCH="$(go env GOARCH)"; \
    cp "${SYSPRIMS_DIR}/lib-shared/linux-${ARCH}/libsysprims_ffi.so" /out/libsysprims_ffi.so

# ── Shared runtime base (binary + libsysprims_ffi.so + non-root user) ────────
FROM debian:bookworm-slim AS runtime-base

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --system --uid 10001 --create-home --home-dir /home/namelens --shell /usr/sbin/nologin namelens \
    && mkdir -p /data /home/namelens/.config/namelens /home/namelens/.local/share/namelens \
    && chown -R namelens:namelens /data /home/namelens

COPY --from=builder /out/namelens /usr/local/bin/namelens
COPY --from=builder /out/libsysprims_ffi.so /usr/local/lib/libsysprims_ffi.so
RUN ldconfig

ENV XDG_DATA_HOME=/data \
    XDG_CONFIG_HOME=/home/namelens/.config \
    NAMELENS_SERVER_WRITE_TIMEOUT=240s

VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD ["curl", "--fail", "--silent", "http://127.0.0.1:8080/health/ready"]

# ── Recipe #1: Fly.io + Tailscale-on-Fly (private tailnet only, no public IPs)
FROM tailscale/tailscale:stable AS tailscale-bin

FROM runtime-base AS fly-tailscale

COPY --from=tailscale-bin /usr/local/bin/tailscaled /usr/local/bin/tailscaled
COPY --from=tailscale-bin /usr/local/bin/tailscale /usr/local/bin/tailscale
COPY deploy/recipes/fly-tailscale/entrypoint.sh /usr/local/bin/fly-tailscale-entrypoint.sh

RUN chmod 0755 /usr/local/bin/fly-tailscale-entrypoint.sh \
    && mkdir -p /var/run/tailscale /data/tailscale \
    && chown -R namelens:namelens /var/run/tailscale /data/tailscale

USER namelens
ENTRYPOINT ["/usr/local/bin/fly-tailscale-entrypoint.sh"]
CMD []

# ── Default provider-agnostic runtime image (final stage = default target) ───
FROM runtime-base AS runtime

USER namelens
ENTRYPOINT ["/usr/local/bin/namelens"]
CMD ["serve", "--host", "0.0.0.0", "--port", "8080"]
