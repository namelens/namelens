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

# Materialize TS_AUTHKEY into a 0600 temp file and unset the env var BEFORE
# launching tailscaled or any other child process so no child inherits it.
TS_AUTHKEY_FILE="$(mktemp)"
chmod 600 "${TS_AUTHKEY_FILE}"
printf '%s' "${TS_AUTHKEY}" > "${TS_AUTHKEY_FILE}"
unset TS_AUTHKEY

TS_PID=""
cleanup() {
    rm -f "${TS_AUTHKEY_FILE}" 2> /dev/null || true
    if [ -n "${TS_PID}" ]; then
        kill "${TS_PID}" 2> /dev/null || true
    fi
}
trap cleanup EXIT INT TERM

tailscaled \
    --tun=userspace-networking \
    --statedir="${TS_STATE_DIR}" \
    --socket="${TS_SOCKET}" &
TS_PID=$!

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

# Build tailscale up arguments without logging auth key or exposing it in argv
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

# Expose local namelens via tailscale serve (works under userspace networking
# and injects X-Forwarded-For so AuthMiddleware enforces API key auth on tailnet
# callers when NAMELENS_CONTROL_PLANE_API_KEY is configured).
if [ "${TS_SERVE_HTTPS}" = "1" ]; then
    tailscale --socket="${TS_SOCKET}" serve --bg "http://127.0.0.1:${NAMELENS_PORT}"
else
    tailscale --socket="${TS_SOCKET}" serve --bg --http=80 "http://127.0.0.1:${NAMELENS_PORT}"
fi

exec /usr/local/bin/namelens serve --host 127.0.0.1 --port "${NAMELENS_PORT}" "$@"
