# Rough Mockups — User Flow & System Interaction Sketches

## Sources
- [intent-statement] Intent statement from intent-capture stage
- [scope-document] Scope document from scope-definition stage
- [intent-backlog] Intent backlog from scope-definition stage
- [Q1] Entry points: dashboard, CLI, and Kubernetes CRDs/manifests sharing one API surface [Q1]
- [Q2] Core happy path: install operator → connect cluster → auto-discover workloads → view monitoring dashboard → investigate via CLI/chatbot [Q2]
- [Q3] Information hierarchy: cluster → namespace/tenant → workload/service → pod/container → telemetry [Q3]
- [Q4] Design system: greenfield — Grafana/Kubernetes dashboard patterns [Q4]
- [Q5] Form factors: desktop web + CLI terminal [Q5]
- [Q6] Accessibility: WCAG 2.1 AA, keyboard-only, screen reader support [Q6]
- [Q7] System interactions: operator ↔ Kubernetes API ↔ collectors → storage → Grafana → dashboard/CLI/chatbot [Q7]

## Core User Flow (Happy Path) [Q2]

```mermaid
flowchart TD
    A[Platform admin installs operator<br/>CRDs + controllers] --> B[Connects cluster<br/>dashboard, CLI, or manifest]
    B --> C[Operator auto-discovers workloads<br/>and detects CNI/CSI/kernel capabilities]
    C --> D[Collectors deployed<br/>OTel + optional eBPF]
    D --> E[Developer opens workload in dashboard or CLI]
    E --> F[Monitoring dashboards show health,<br/>metrics, logs, traces]
    F --> G{Security gate on deploy}
    G -- image passes policy --> H[Workload admitted<br/>telemetry visible]
    G -- image violates policy --> I[Deployment blocked<br/>auditable reason shown]
    I --> J[Developer investigates via CLI/chatbot]
    H --> K[Investigate issue via CLI/chatbot/RAG]
    K --> L[Root cause + remediation]
```

Text fallback: install operator → connect cluster → auto-discover workloads → deploy collectors → open workload in dashboard/CLI → view monitoring dashboards → security gate evaluates deployment → pass: workload admitted, telemetry flows; fail: deployment blocked with an auditable reason → investigate via CLI/chatbot → root cause and remediation.

## Persona Entry Paths [Q1][Q3]

| Persona | Primary Entry | Path Through Hierarchy |
|---------|---------------|------------------------|
| Platform admin / SRE | Dashboard + CLI | Cluster → namespace/tenant → workload → telemetry |
| Developer | CLI + CRDs/manifests + dashboard | Workload/service → pod/container → logs/traces → chatbot investigation |
| Security Lead | Dashboard + CRD policies | Security gate decisions → findings → policy/extension SPI |
| FinOps | Dashboard (Optimize) | Tenant/namespace → cost allocation (basic) |
| Data engineer | CLI + CRDs (DataBackend) | Ingestion → storage → analytics/RAG backends |

## System Context Diagram [Q7]

```mermaid
flowchart LR
    subgraph EntryPoints[Entry Points — one API surface]
        UI[Dashboard UI<br/>TypeScript]
        CLI[CLI<br/>Go/Cobra]
        CRD[Kubernetes CRDs/Manifests<br/>GitOps: ArgoCD/Flux]
    end
    subgraph ControlPlane[Control Plane]
        OP[Monitoring Operator<br/>Operator SDK / Go]
        API[Operator API server]
        WH[Admission Webhook<br/>agentic security gate]
        POL[Policy engine<br/>extensible security framework]
    end
    subgraph DataPlane[Data Plane]
        K8S[Kubernetes API]
        OTel[OTel Collectors]
        eBPF[eBPF agent<br/>profiling / tracing]
        SCAN[Vulnerability scanner<br/>SBOM + CVE DB]
    end
    subgraph Storage[Storage & Analytics — pluggable]
        KAFKA[(Kafka / Kinesis)]
        TSDB[(Prometheus / Mimir TSDB)]
        OBJ[(Object store: S3 / MinIO)]
        COL[(ClickHouse / TimescaleDB)]
        VEC[(Vector store: pgvector / Qdrant)]
    end
    subgraph Consume[Consumption]
        GRAF[Grafana stack<br/>Prometheus, Loki, Tempo, Mimir]
        RAG[RAG pipeline + AI agents]
        CHAT[LLM chatbot<br/>pluggable local/remote model]
    end

    UI --> API
    CLI --> API
    CRD --> K8S
    API --> OP
    OP --> K8S
    K8S --> WH
    WH --> SCAN
    WH --> POL
    K8S --> OTel
    K8S --> eBPF
    OTel --> KAFKA
    eBPF --> KAFKA
    KAFKA --> TSDB
    KAFKA --> OBJ
    KAFKA --> COL
    TSDB --> GRAF
    OBJ --> COL
    COL --> RAG
    OBJ --> RAG
    RAG --> VEC
    VEC --> CHAT
    GRAF --> UI
    GRAF --> CLI
    CHAT --> UI
    CHAT --> CLI
    SCAN --> POL
    POL --> WH
```

Text fallback: Dashboard UI, CLI, and GitOps manifests all act on the same operator API and Kubernetes CRDs. The operator reconciles CRDs against the Kubernetes API. Deployments pass through the admission webhook, which consults the vulnerability scanner and policy engine before admission. Kubernetes workloads emit telemetry to OTel collectors and an optional eBPF agent, which write into Kafka/Kinesis (or optional cloud adapters). Storage is pluggable: Prometheus/Mimir TSDB, object storage, ClickHouse/TimescaleDB, and a vector store. Grafana reads the TSDB and serves dashboards to the dashboard UI and CLI; the RAG pipeline and AI agents read analytics/object storage into the vector store, and the LLM chatbot queries it and returns answers to the dashboard and CLI.

## Key Interaction Flows

### Flow 1 — Install & Cluster Connection [Q2][Q7]
1. Platform admin applies the operator bundle (Helm/manifests) in an on-prem/air-gapped cluster.
2. Operator installs CRDs and controllers; dashboard/CLI become available.
3. Admin connects the cluster via the dashboard/CLI or by creating a cluster CRD.
4. Operator runs capability detection (kernel/BTF, CNI, CSI, Grafana stack presence) and reports status.
5. Admin accepts auto-discovery of workloads and collector deployment (OTel DaemonSet, optional eBPF agent).
6. Operator deploys/adopts the Grafana stack or connects to an existing one.

### Flow 2 — Deploy & Agentic Security Gate [Q7]
```mermaid
sequenceDiagram
    participant Dev as Developer / CI
    participant K8S as Kubernetes API
    participant WH as Admission Webhook
    participant SCAN as Scanner (SBOM + CVE)
    participant POL as Policy Engine
    participant Audit as Audit Log
    Dev->>K8S: Apply workload manifest
    K8S->>WH: AdmissionReview
    WH->>SCAN: Scan image digest
    SCAN-->>WH: Findings + SBOM
    WH->>POL: Evaluate against SecurityPolicy
    alt policy passes
        POL-->>WH: allow
        WH->>Audit: record decision (allowed + reason)
        WH-->>K8S: admit
    else policy violates
        POL-->>WH: deny(reason)
        WH->>Audit: record decision (blocked + reason + SBOM ref)
        WH-->>K8S: deny with human-readable reason
    end
```
Text fallback: the developer applies a workload; Kubernetes calls the admission webhook; the webhook scans the image and evaluates policy; on pass the workload is admitted and the decision recorded; on violation the admission is denied with an auditable reason.

### Flow 3 — Investigate from Dashboard/CLI/Chatbot [Q2][Q7]
1. Starting from an alert or workload detail [Q3 hierarchy], the user opens the investigation surface.
2. CLI run returns table/JSON; dashboard shows charts and logs; assistant accepts natural-language queries.
3. The chatbot queries the RAG pipeline (vector store over logs/traces/alerts/docs) and cites the source chunks.
4. The user can drill into a cited trace/log in the monitoring dashboards.
5. The investigation can be saved and shared (dashboard) or scripted (CLI).

### Flow 4 — Data Backend Configuration (Phase 2) [Q7]
1. Platform admin opens Settings → Data Pipeline (or edits DataBackend CRD).
2. Admin selects streaming (Kafka/Kinesis), object storage, TSDB/columnar store, and vector store.
3. Operator validates connectivity and applies configuration.
4. Telemetry flows through the configured pipeline; status visible in dashboard/CLI.

## Information Architecture Outline [Q3]

```
Clusters (top-level selector)
└── Tenant / Namespace
    ├── Workloads / Services
    │   └── Pods / Containers
    │       └── Telemetry: metrics · logs · traces · profiles · vulnerabilities
    ├── Policies (SecurityPolicy CRDs)
    ├── Alerts & Incidents
    └── Cost allocation (basic)

Capability workspaces (cross-cutting)
├── Observe: Overview · Dashboards · Alerts
├── Secure: Security Gate · Policies · CNI/CSI posture · Cyber intel
├── Investigate: Console · Chatbot · Profiles · AI analysis
├── Optimize: FinOps basic · Scaling insights
└── Settings: Clusters · Tenants · RBAC · Data Pipeline · Integrations
```

## Contradiction Analysis [Q1]–[Q7]
- **Scope vs. UX ambition:** the intent statement includes an LLM chatbot and AI agents; these are nice-to-have for v1 and sequenced Phase 2/3 (scope-document), so Phase 1 wireframes provide the investigation console stub and CLI equivalents, with the chat surface landing in Phase 2. No Phase 1 capability depends on the chatbot.
- **Three entry points vs. single source of truth:** resolved by making CRDs the shared API object model — dashboard and CLI never hold divergent state [Q1].
- **Desktop + CLI vs. accessibility:** CLI is inherently keyboard-first; dashboard screens carry explicit WCAG 2.1 AA notes per screen [Q5][Q6].
- **Grafana embedded vs. custom design system:** greenfield with familiar Grafana patterns [Q4]; Grafana panels are embedded rather than re-implemented, preserving accessibility responsibilities on the embed wrapper and the embedded Grafana instance.
- **Air-gapped constraint:** the capability detector on S-01 surfaces offline-bundle status; investigation/chatbot model provider label shows local vs. remote model.
- **Grafana AGPLv3:** dashboard embeds Grafana as a separately deployed service, not linked into the operator binary.
