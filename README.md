# ProxyApp Operator

**ProxyApp Operator** is a Kubernetes operator that exposes applications running *outside* your Kubernetes cluster (NAS web UIs, hypervisors, external Portainer instances, home/lab appliances, legacy VMs) through your in-cluster **Traefik** ingress proxy.

Instead of hand-maintaining three separate manifests for every external service, you declare a single `ProxyApp` custom resource and the operator creates and reconciles:

| Generated Resource | Details |
|---|---|
| `Service` (`v1`) | `ClusterIP` with **no selector** and one named TCP port (`http` or `https`) |
| `EndpointSlice` (`discovery.k8s.io/v1`) | `IPv4` target IP, `conditions.ready: true`, port name matching the Service, `endpointslice.kubernetes.io/managed-by: proxyapp-operator` |
| `IngressRoute` (`traefik.io/v1alpha1`) | Explicitly pinned to **one** configured `entryPoint`, `Host()` match rule, optional `middlewares`, and your tier's configured `tls` policy |

All generated resources live in the `ProxyApp`'s namespace, carry `ownerReferences`, and are reconciled on drift (manual edits or deletions are automatically reverted). Labels and annotations on the `ProxyApp` (such as Argo CD tracking metadata) are **never** copied onto generated child resources.

---

## Requirements

- **Kubernetes** 1.25+
- **Traefik 3.1 or later** with the Kubernetes CRD provider (`providers.kubernetesCRD`) enabled — Traefik 3.1+ is required so `EndpointSlice` resources are read directly instead of deprecated `Endpoints`.
- **Traefik CRDs** (`traefik.io/v1alpha1`: `IngressRoute`, `Middleware`) installed in the cluster.

---

## Concepts: Exposure Types, Domains & TLS

Every `ProxyApp` specifies one of three fixed exposure tiers in `spec.type`: `public`, `private`, or `internal`. At install time, you configure each tier's **Traefik entryPoint**, **domain suffix**, and **TLS mode** (or disable tiers you do not use).

> **Fail-safe defaults:** There are **no hardcoded default domain suffixes**. Every enabled tier must have `domainSuffix` configured at installation time, or both Helm and the operator binary will refuse to start. EntryPoints default to `websecure` unless overridden.

### Domain Rules per Type

| `spec.type` | Default `entryPoint` | Domain Validation Rule |
|---|---|---|
| `public` | `websecure` | Any subdomain `*.<public.domainSuffix>`, **excluding** `<private.domainSuffix>` and `<internal.domainSuffix>` |
| `private` | `websecure` | **Exactly one** DNS label before `.<private.domainSuffix>` (safe for single-level wildcard certificates) |
| `internal` | `websecure` | **Exactly one** DNS label before `.<internal.domainSuffix>` (safe for single-level wildcard certificates) |

If a `ProxyApp`'s domain violates its tier's rule — or references a disabled tier — the operator creates **no route**, deletes any previously created route, emits a Warning Event, and sets `Ready=False` (`DomainInvalid` or `TypeDisabled`).

### Per-Type TLS Modes

Each tier (`public`, `private`, `internal`) independently supports three TLS modes on generated `IngressRoute` resources:

1. **`none`** *(default)* — Omits `spec.tls` completely so the `IngressRoute` inherits TLS settings (certificate resolver, wildcard domains, or default TLSStore certificate) directly from the Traefik `entryPoint` static configuration.
2. **`certResolver`** — Populates `spec.tls.certResolver` on the `IngressRoute`:
   - Leave `domains` empty to let Traefik request per-host certificates from the `Host(...)` rule (e.g. HTTP-01 / TLS-ALPN-01).
   - Set `domains` (`main` + optional `sans`) to request or bind wildcard certificates (e.g. DNS-01).
3. **`secretName`** — Populates `spec.tls.secretName` referencing a Kubernetes TLS `Secret` in the `ProxyApp`'s namespace (useful with `cert-manager` or secret replication tools like Reflector).

---

## Installation

Pre-built multi-arch (`linux/amd64`, `linux/arm64`) container images and an OCI Helm chart are published to GitHub Container Registry on every `v*` release:

- **Container image:** `ghcr.io/andrei-indreies/proxyapp:v0.0.1`
- **Helm chart (OCI):** `oci://ghcr.io/andrei-indreies/charts/proxyapp-operator`

---

### Option 1: Helm Chart from GHCR (Recommended)

Create a `my-values.yaml` file describing your domain suffixes, Traefik entryPoints, and TLS setup:

```yaml
config:
  types:
    public:
      enabled: true
      entryPoint: websecure
      domainSuffix: example.com
      tls:
        mode: certResolver
        certResolver: letsencrypt

    private:
      enabled: true
      entryPoint: wss-priv          # or "websecure" if sharing one entryPoint
      domainSuffix: private.example.com
      tls:
        # Inherit TLS configured on the wss-priv entryPoint in Traefik
        mode: none

    internal:
      enabled: true
      entryPoint: wss-int
      domainSuffix: internal.example.com
      tls:
        # Or use a DNS-01 wildcard certResolver / TLS Secret:
        mode: certResolver
        certResolver: cloudflare-dns
        domains:
          - main: "*.internal.example.com"
            sans:
              - "internal.example.com"
```

> **Tip:** Only need `public` and `private`? Set `config.types.internal.enabled: false` and leave its `domainSuffix` empty.

Install the chart directly from GHCR (CRDs are installed automatically by Helm):

```sh
helm upgrade --install proxyapp-operator \
  oci://ghcr.io/andrei-indreies/charts/proxyapp-operator \
  --version 0.0.1 \
  --namespace proxyapp-system \
  --create-namespace \
  -f my-values.yaml
```

*(Or from a local checkout: `helm upgrade --install proxyapp-operator ./charts/proxyapp-operator -n proxyapp-system --create-namespace -f my-values.yaml`.)*

---

### Option 2: Kustomize / Standalone Manifest

1. Edit `config/manager/controller_config.yaml` and fill in `domainSuffix` (and optional `entryPoint` / `tls` settings) for each enabled tier.
2. Deploy directly or render a single `dist/install.yaml` bundle for GitOps / Argo CD:

```sh
# Deploy directly to the current cluster
make deploy IMG=ghcr.io/andrei-indreies/proxyapp:v0.0.1

# Or render a consolidated manifest at dist/install.yaml
make build-installer IMG=ghcr.io/andrei-indreies/proxyapp:v0.0.1
```

---

## Usage

### Example `ProxyApp`

```yaml
apiVersion: proxy.drewspace.ro/v1alpha1
kind: ProxyApp
metadata:
  name: truenas
  namespace: external-apps
spec:
  type: private                      # required: public | private | internal (no default)
  domain: truenas.private.example.com
  target:
    ip: 192.168.1.50                 # IPv4; loopback (127.0.0.0/8) and link-local (169.254.0.0/16) rejected
    port: 443                        # 1-65535
    scheme: https                    # http (default) | https
  middlewares:                       # optional, order preserved
    - name: my-auth                  # existing Traefik Middleware in the same namespace
```

Sample manifests for TrueNAS and Portainer are provided in [`config/samples/`](config/samples/). Edit the domains and target IPs, then apply:

```sh
kubectl apply -k config/samples
kubectl get proxyapps -A
```

Example output:

```text
NAMESPACE       NAME        TYPE       DOMAIN                          TARGET                      READY   AGE
external-apps   truenas     private    truenas.private.example.com     https://192.168.1.50:443    True    1m
external-apps   portainer   internal   portainer.internal.example.com  https://192.168.1.51:9443   True    1m
```

### Operational Behaviour & Safety Guarantees

- **Explicit Single EntryPoint:** Generated `IngressRoute` resources always set `spec.entryPoints` to a single entry. Leaving `entryPoints` empty in Traefik binds to *all* entryPoints, which could accidentally expose private apps publicly.
- **Middleware Fail-Closed Protection:** If any `Middleware` listed in `spec.middlewares` does not exist in the `ProxyApp`'s namespace (or is later deleted), the operator immediately removes the `IngressRoute` so the target is **never** exposed unprotected, sets `Ready=False` (`MiddlewareNotFound`), and watches `Middleware` resources to recover automatically as soon as it is created.
- **Cluster-Wide Domain Conflict Resolution:** If two `ProxyApp` resources in any namespace claim the same domain, the **oldest** (`metadata.creationTimestamp`) wins. Newer duplicates get `Ready=False` (`DomainConflict`) with no route created, and automatically take over if the older `ProxyApp` is deleted or changes domain.
- **Foreign Resource Protection:** If a `Service`, `EndpointSlice`, or `IngressRoute` with the same name already exists and is not owned by the `ProxyApp`, the operator refuses to overwrite or delete it (`Ready=False` / `ReconcileError`).
- **Clean Deletion:** A finalizer (`proxy.drewspace.ro/finalizer`) deletes the `IngressRoute` first, followed by the `EndpointSlice` and `Service`, in addition to Kubernetes `ownerReferences`.

### Status `Ready` Reasons

| Reason | `Ready` | Description |
|---|---|---|
| `Reconciled` | `True` | `Service`, `EndpointSlice`, and `IngressRoute` are synced and active. |
| `DomainInvalid` | `False` | `spec.domain` breaks the configured rule for `spec.type`. No route exists. |
| `TypeDisabled` | `False` | `spec.type` is disabled in the operator configuration. No route exists. |
| `DomainConflict` | `False` | An older valid `ProxyApp` already claims `spec.domain`. No route exists. |
| `MiddlewareNotFound` | `False` | A referenced Traefik `Middleware` is missing in the namespace. No route exists. |
| `ReconcileError` | `False` | Kubernetes API error or name collision with an unowned resource. |

---

## Configuration Reference (Flags & Environment Variables)

Configuration is loaded in order of increasing precedence:
`built-in defaults` < `--config` YAML file < `PROXYAPP_*` environment variables < explicit CLI flags.

| CLI Flag | Environment Variable | Default | Description |
|---|---|---|---|
| `--config` | `PROXYAPP_CONFIG` | `""` | Path to YAML config file |
| `--<tier>-enabled` | `PROXYAPP_<TIER>_ENABLED` | `true` | Enable `<tier>` (`public`, `private`, `internal`) |
| `--<tier>-entrypoint` | `PROXYAPP_<TIER>_ENTRYPOINT` | `websecure` | Traefik entryPoint for `<tier>` |
| `--<tier>-domain-suffix` | `PROXYAPP_<TIER>_DOMAIN_SUFFIX` | `""` *(required)* | Base domain suffix for `<tier>` |
| `--<tier>-tls-mode` | `PROXYAPP_<TIER>_TLS_MODE` | `none` | `none`, `certResolver`, or `secretName` |
| `--<tier>-tls-cert-resolver` | `PROXYAPP_<TIER>_TLS_CERT_RESOLVER` | `""` | Traefik certResolver when mode is `certResolver` |
| `--<tier>-tls-secret-name` | `PROXYAPP_<TIER>_TLS_SECRET_NAME` | `""` | TLS Secret name when mode is `secretName` |

*(Note: wildcard `tls.domains` lists are configured via the YAML config file / Helm `values.yaml`.)*

---

## RBAC Permissions

The operator uses least-privilege RBAC:
- `proxy.drewspace.ro` (`proxyapps`, `proxyapps/status`, `proxyapps/finalizers`): `get`, `list`, `watch`, `update`, `patch`
- `core` (`services`), `discovery.k8s.io` (`endpointslices`), `traefik.io` (`ingressroutes`): `get`, `list`, `watch`, `create`, `update`, `patch`, `delete`
- `traefik.io` (`middlewares`): `get`, `list`, `watch` *(read-only)*
- `core` and `events.k8s.io` (`events`): `create`, `patch`

---

## Development & Testing

```sh
# Run unit tests + envtest controller suite (loads ProxyApp + Traefik v3.1 CRDs)
make test

# Lint the Helm chart with sample values
make helm-lint

# Regenerate CRD, RBAC, Helm chart CRD copy, and DeepCopy code
make manifests generate

# Run the operator locally against your current kubeconfig
make run ARGS="--config=./my-local-config.yaml"
```
