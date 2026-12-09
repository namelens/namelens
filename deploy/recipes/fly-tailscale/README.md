# Recipe #1: Private Fly.io + Tailscale-on-Fly (`fly-tailscale`)

Runs `namelens serve` on a private Fly.io machine joined to your Tailscale
tailnet with **no public IPs** and **no public Fly services**.

## Prerequisites

- `flyctl` authenticated to your Fly organization
- A Tailscale auth key (tagged/ephemeral or reusable per your tailnet ACL)
- Optional upstream provider API keys (`XAI_API_KEY`, `OPENAI_API_KEY`,
  `ANTHROPIC_API_KEY`, `GITHUB_TOKEN`) stored in your secret manager

## 1. Provision app & volume (no public IPs)

Copy `fly.toml.template` to a local untracked file (do **not** commit real app
names or regions) and fill in `<YOUR_FLY_APP_NAME>`, `<YOUR_FLY_REGION>`, and
`<YOUR_TAILSCALE_HOSTNAME>`:

```bash
cp deploy/recipes/fly-tailscale/fly.toml.template /tmp/namelens.fly.toml

fly apps create <YOUR_FLY_APP_NAME> --org <YOUR_FLY_ORG>
fly volumes create namelens_data \
  --app <YOUR_FLY_APP_NAME> \
  --region <YOUR_FLY_REGION> \
  --size 1
```

## 2. Inject secrets at runtime (never committed)

Generate a control-plane API key locally (or set
`NAMELENS_ALLOW_UNAUTHENTICATED=1` if you intentionally rely on tailnet ACLs
only for an initial private trial):

```bash
namelens serve --generate-key
```

Pipe secrets into Fly from your secret store (never pass secrets in shell
history or committed files):

```bash
fly secrets import --app <YOUR_FLY_APP_NAME> <<'EOF'
TS_AUTHKEY=<from-secret-store>
NAMELENS_CONTROL_PLANE_API_KEY=<from-secret-store>
XAI_API_KEY=<optional-from-secret-store>
OPENAI_API_KEY=<optional-from-secret-store>
ANTHROPIC_API_KEY=<optional-from-secret-store>
GITHUB_TOKEN=<optional-from-secret-store>
EOF
```

## 3. Deploy & verify zero public ingress

```bash
fly deploy --config /tmp/namelens.fly.toml --remote-only

# Confirm ZERO public IPv4/IPv6 addresses are allocated:
fly ips list --app <YOUR_FLY_APP_NAME>
# If any public IP was allocated by default, release it:
# fly ips release <ip> --app <YOUR_FLY_APP_NAME>
```

## 4. Smoke test over Tailscale

From any machine on your tailnet (with zero upstream provider keys on the
client):

```bash
# Health check
curl -fsS "https://<YOUR_TAILSCALE_HOSTNAME>.<YOUR_TAILNET>.ts.net/health/ready"

# Authenticated deterministic check
curl -fsS -X POST \
  -H "Authorization: Bearer ${NAMELENS_CONTROL_PLANE_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"name":"example-probe","profile":"minimal"}' \
  "https://<YOUR_TAILSCALE_HOSTNAME>.<YOUR_TAILNET>.ts.net/v1/check"

# Authenticated read-only MCP Streamable HTTP tools/list
curl -fsS -X POST \
  -H "Authorization: Bearer ${NAMELENS_CONTROL_PLANE_API_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' \
  "https://<YOUR_TAILSCALE_HOSTNAME>.<YOUR_TAILNET>.ts.net/mcp"
```
