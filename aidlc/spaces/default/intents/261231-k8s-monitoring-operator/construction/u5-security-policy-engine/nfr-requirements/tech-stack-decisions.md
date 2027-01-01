# U5 SecurityPolicyEngine — Technology Stack Decisions

Derived from inception NFRs: NFR6, NFR8, NFR10, NFR11, project.md constraints.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## TSD1 — Language & Runtime

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Primary language** | Go 1.23+ | Team expertise; Kubernetes ecosystem; performance; static typing |
| **Runtime** | Distroless static (gcr.io/distroless/static:nonroot) | Minimal attack surface; no shell; non-root; read-only fs |
| **Go version** | 1.23 (or latest stable at release) | Security patches; performance improvements |
| **Module proxy** | Offline vendored (`go mod vendor`) | Air-gap compatible; reproducible builds |

---

## TSD2 — Kubernetes Integration

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Controller framework** | controller-runtime v0.19+ (Kubebuilder v4) | Standard; CRD/webhook generation; leader election |
| **API machinery** | k8s.io/api, apimachinery, client-go v0.30+ | Kubernetes 1.27+ compatibility |
| **Admission webhook** | Validating + Mutating (when Warn mode) | Native K8s; fail-closed via `failurePolicy: Fail` |
| **CRD generation** | controller-gen (manifests + deepcopy) | Never hand-edit generated code |
| **Conversion webhook** | v1alpha1 → v1beta1 (future) | Versioning policy |
| **Scheme registration** | All types in `api/v1alpha1/` + `apiextensions/v1` | Integration test fix |

---

## TSD3 — Security & Cryptography

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **TLS/certificates** | cert-manager + OperatorCore CA | Automated rotation; mTLS everywhere |
| **Image verification** | sigstore/cosign (Go library) | Industry standard; keyless/KMS support |
| **Audit chain hashing** | SHA-256 (Go `crypto/sha256`) | FIPS-compatible; fast |
| **UUID generation** | UUIDv7 (github.com/google/uuid) | Time-ordered; unique |
| **JWT/OIDC** | golang-jwt/v5 + coreos/go-oidc | Standard; validated in middleware |

---

## TSD4 — Storage & Messaging

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Audit chain storage** | etcd via `AuditAnchor` CRD | Native K8s; tamper-evident; no extra DB |
| **Local buffer** | In-memory ring buffer (Go `chan`) | Fast; bounded; survives sidecar restart via webhook pod |
| **Async messaging** | Kafka (Strimzi operator) | Contract 25; durable; replayable |
| **ConfigMaps** | TrustedRootRefs, OperatorConfig | Native K8s; informer-based watch |
| **Secrets** | K8s Secrets (TLS certs only) | cert-manager managed; no app secrets |

---

## TSD5 — SPI & Extensibility

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **SPI protocol** | HTTP/JSON (Contract 5) | Simple; broad compatibility; adequate latency |
| **External adapters** | Separate container/pod; mTLS | Isolation; independent lifecycle |
| **Built-in evaluators** | Compiled into binary | Zero deployment overhead; always available |
| **Registration** | Code (built-in) + CRD (external) | Flexible; override semantics |
| **Health check** | HTTP `GET /health` (5s timeout) | Standard; works for any adapter |

---

## TSD6 — Observability Stack

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Metrics** | Prometheus (Go client_golang) | Native; kube-state-metrics compatible |
| **Logging** | Structured JSON (zerolog) | Fast; structured; redaction support |
| **Tracing** | OpenTelemetry Go SDK (OTLP/gRPC) | Vendor-neutral; integrates with OTelCollector |
| **Health** | HTTP endpoints (`/healthz`, `/readyz`) | K8s native; liveness/readiness probes |

---

## TSD7 — Testing & Quality

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Unit tests** | Go `testing` + testify | Standard; table-driven |
| **Integration tests** | envtest (controller-runtime) | Fast; no cluster needed |
| **E2E tests** | kind/k3d | Real cluster; CI compatible |
| **Lint** | golangci-lint v2 (gosec, govet, staticcheck, etc.) | Security + quality |
| **Vuln scan** | govulncheck | Go-specific |
| **Coverage** | `go test -covermode=atomic` | 80% floor (excluding generated) |
| **Race detection** | `go test -race` | Concurrency bugs |
| **License compliance** | license-check (FOSSology/Go license classifier) | AGPL block in operator binary (SR2.3) |

---

## TSD8 — Build & Release

| Decision | Choice | Rationale |
|----------|--------|-----------|
| **Build system** | Go modules + Make | Standard; reproducible |
| **Container build** | `go build -trimpath` + distroless | Reproducible; minimal |
| **Multi-arch** | `gox` or `ko` (amd64, arm64) | NFR6.3 |
| **SBOM** | Syft (SPDX/CycloneDX) | NFR3.4 |
| **Signing** | Cosign keyless + Rekor | Provenance |
| **Release artifacts** | OCI images, Helm chart, plain manifests | NFR6.5 |

---

## TSD9 — Dependencies (Pinned)

### TSD9.1 — Direct Dependencies (go.mod)

```go
module monitoring.platform.io/operator-core

go 1.23

require (
    github.com/go-logr/logr v1.4.1
    github.com/prometheus/client_golang v1.20.0
    github.com/sigstore/cosign/v2 v2.4.0
    github.com/google/uuid v1.6.0
    github.com/zerolog/zerolog v1.32.0
    go.opentelemetry.io/otel v1.26.0
    go.opentelemetry.io/otel/exporters/otlp/otlpgrpc v1.26.0
    k8s.io/api v0.30.0
    k8s.io/apimachinery v0.30.0
    k8s.io/client-go v0.30.0
    k8s.io/apiextensions-apiserver v0.30.0
    sigs.k8s.io/controller-runtime v0.19.0
    sigs.k8s.io/controller-tools v0.17.0
    sigs.k8s.io/yaml v1.5.0
)
```

### TSD9.2 — Security-Critical Indirect (audited)

| Package | Version | Purpose | Audit |
|---------|---------|---------|-------|
| golang.org/x/crypto | latest | TLS, crypto | govulncheck |
| golang.org/x/net | latest | HTTP/2 | govulncheck |
| golang.org/x/oauth2 | latest | OIDC | govulncheck |
| k8s.io/utils | latest | Pointer helpers | govulncheck |

---

## TSD10 — Compatibility Matrix (NFR6)

| Component | Supported Versions |
|-----------|-------------------|
| Kubernetes | 1.27, 1.28, 1.29, 1.30 (current upstream at release) |
| OpenTelemetry Collector | 0.110+ (stable) |
| Prometheus | 2.50+ |
| Grafana | 10.0+ (AGPL, separate deploy) |
| Helm | 3.12+ |
| cert-manager | 1.13+ |
| Strimzi (Kafka) | 0.38+ |
| Linux kernel (eBPF) | 5.4+ with BTF (NFR6.2) |
| Architecture | amd64, arm64 |

---

## TSD11 — Air-Gap / Offline Support (NFR6.6)

| Requirement | Implementation |
|-------------|----------------|
| No external network calls | All images from private registry; ConfigMaps for trust roots |
| Vulnerability DB mirror | Offline NVD/GitHub Advisory mirror; scheduled refresh via CronJob |
| Container images | Vendored in OCI bundle (U15); no `latest` tags |
| Go modules | `go mod vendor` committed; no proxy at build |
| Helm charts | Packaged in release bundle; no chart repo needed |
| External adapters | Optional; only if configured; air-gap compatible images |

---

## TSD12 — ADR References

| ADR | Title | Status |
|-----|-------|--------|
| ADR-001 | API Group and Versioning | Accepted |
| ADR-002 | Admission Fail-Closed and Audit | Accepted |
| ADR-003 | Port/Adapter Boundary | Accepted |
| ADR-004 | Discovery Model | Accepted |
| ADR-005 | Operator Config Degraded Lifecycle | Accepted |
| ADR-006 | Security Policy SPI Design | Accepted |
| ADR-007 | Audit Anchor Chain Storage | Accepted |
| ADR-008 | Mutating Webhook for Warn Mode | Accepted |