#!/usr/bin/env bash
# Private Fly.io + Tailscale-on-Fly entrypoint for namelens serve.
# Runs tailscaled in userspace networking mode (no NET_ADMIN/TUN required),
# joins the tailnet using runtime TS_AUTHKEY, and exposes namelens over the
# tailnet only (zero public Fly services or IPs).
set -euo pipefail

: "${TS_AUTHKEY:?TS_AUTHKEY must be set via platform secret store (e.g. fly secrets set)}"
TS_HOSTNAME="${TS_HOSTNAME:-namelens}"
TS_STATE_DIR="${TS_STATE_DIR:-/data/tailscale}"
TS_SOCKET="${TS_SOCKET:-/var/run/tailscale/tailscaled.sock}"
TS_SERVE_HTTPS="${TS_SERVE_HTTPS:-1}"
NAMELENS_PORT="${NAMELENS_PORT:-8080}"

mkdir -p "${TS_STATE_DIR}" "$(dirname "${TS_SOCKET}")"

tailscaled \
    --tun=userspace-networking \
    --statedir="${TS_STATE_DIR}" \
    --socket="${TS_SOCKET}" &
TS_PID=$!

TS_AUTHKEY_FILE=""
cleanup() {
    rm -f "${TS_AUTHKEY_FILE}" 2> /dev/null || true
    kill "${TS_PID}" 2> /dev/null || true
}
trap cleanup EXIT INT TERM

# Wait for tailscaled socket
for _ in $(seq 1 30); do
    if [ -S "${TS_SOCKET}" ]; then
        break
    fi
    sleep 0.5
done
[ -S "${TS_SOCKET}" ] || {
    echo "error: tailscaled socket did not appear at ${TS_SOCKET}" >&2
    exit 1
}

# Write auth key to a 0600 temp file so it does not appear in process argv
TS_AUTHKEY_FILE="$(mktemp)"
chmod 600 "${TS_AUTHKEY_FILE}"
printf '%s' "${TS_AUTHKEY}" > "${TS_AUTHKEY_FILE}"
unset TS_AUTHKEY

# Build tailscale up arguments without logging auth key
up_args=(
    "--socket=${TS_SOCKET}"
    "up"
    "--authkey=file:${TS_AUTHKEY_FILE}"
    "--hostname=${TS_HOSTNAME}"
)
if [ -n "${TS_EXTRA_ARGS:-}" ]; then
    # shellcheck disable=SC2206 # Operator-supplied extra flags (e.g. --advertise-tags=tag:namelens)
    extra=(${TS_EXTRA_ARGS})
    up_args+=("${extra[@]}")
fi

tailscale "${up_args[@]}"
rm -f "${TS_AUTHKEY_FILE}"
TS_AUTHKEY_FILE=""

if [ "${TS_SERVE_HTTPS}" = "1" ]; then
    # Proxy Tailscale HTTPS (443) -> local namelens on 127.0.0.1:${NAMELENS_PORT}.
    # tailscale serve sets X-Forwarded-For so namelens AuthMiddleware treats
    # proxied tailnet callers as non-localhost and enforces API key auth when set.
    tailscale --socket="${TS_SOCKET}" serve --bg "http://127.0.0.1:${NAMELENS_PORT}"
    exec /usr/local/bin/namelens serve --host 127.0.0.1 --port "${NAMELENS_PORT}" "$@"
fi

# Direct tailnet IP binding (no TLS termination inside container)
TS_IP="$(tailscale --socket="${TS_SOCKET}" ip -4 | head -n 1)"
[ -n "${TS_IP}" ] || {
    echo "error: unable to resolve Tailscale IPv4 address" >&2
    exit 1
}
exec /usr/local/bin/namelens serve --host "${TS_IP}" --port "${NAMELENS_PORT}" "$@"
