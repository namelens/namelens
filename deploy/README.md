# Deploying NameLens (N-Recipes Pattern)

This directory provides a generalized, credential-free deployment layout for
running `namelens serve` as a private or internal hosted service.

## Layout

- [`Dockerfile`](Dockerfile) — shared multi-stage Debian/glibc image
  (`-tags sysprims_shared`, non-root user, `/data` persistent cache volume,
  `/health/ready` healthcheck).
- [`.env.example`](.env.example) — complete runtime environment contract
  (variable names and descriptions only; never commit values).
- [`recipes/`](recipes/) — platform-specific deployment recipes sharing the same
  binary and environment contract (`N=1` initially):
  1. [`recipes/fly-tailscale/`](recipes/fly-tailscale/) — private Fly.io machine
     joined to a Tailscale tailnet with zero public IPs.

Future recipes (for example `cloudflare-containers/`, `docker-compose-local/`,
or `systemd-tailscale/`) slot directly under `deploy/recipes/<name>/` without
changing the application binary or environment contract.

## Credential-Free Contract

- No account IDs, app names, tailnet domains, API keys, or auth tokens are
  committed anywhere under `deploy/`.
- Upstream provider keys (`XAI_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`,
  `GITHUB_TOKEN`) live **only** in the server's runtime secret store, never on
  client seats.
- Non-loopback binds fail closed unless `NAMELENS_CONTROL_PLANE_API_KEY` is set
  or `NAMELENS_ALLOW_UNAUTHENTICATED=1` (`--allow-unauthenticated`) is passed
  explicitly for a private network.
- `NAMELENS_DISABLE_INFERENCE=1` disables AI expert calls at startup without
  redeploying or removing secrets.
- When `NAMELENS_ADMIN_TOKEN` is set, `GET /admin/inference` and
  `POST /admin/inference` (`{"disabled": true|false, "reason": "..."}`) provide
  a live bearer-authenticated circuit breaker that takes effect immediately.
- Both `Authorization: Bearer <token>` and `X-API-Key: <token>` are accepted on
  `/v1/*` (and `/mcp` when enabled).
