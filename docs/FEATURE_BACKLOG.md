# `karplens` — Feature Backlog & Community Research

> **Status:** Active Reference & Launch Tracker  
> **Scope:** Karpenter `v1` (`karpenter.sh/v1`) across AWS (`EC2NodeClass`), EKS Auto Mode (`eks.amazonaws.com/v1` `NodeClass`), and AKS Node Autoprovisioning (`AKSNodeClass`).  
> **Design Principle:** 100% read-only Kubernetes API inspection, zero cloud SDK credentials, zero new heavy dependencies, deterministic output for humans and CI.

---

## 1. Community Research Summary (Reddit, GitHub, AWS re:Post)

Synthesizing recurring Karpenter `v1` operator pain points across `r/kubernetes`, `r/aws`, `kubernetes-sigs/karpenter`, `aws/karpenter-provider-aws`, `Azure/karpenter-provider-azure`, and AWS re:Post reveals five dominant operational blind spots:

| Pain Point | Where Operators Hit It | Root Cause in Karpenter v1 | `karplens` Coverage |
| :--- | :--- | :--- | :--- |
| **"Why isn't this node consolidating?"** | `r/kubernetes`, GitHub Issues | PDB deadlocks (`disruptionsAllowed=0`), `do-not-disrupt` annotations, standalone pods, budget starvation, `SpotToSpotConsolidation` disabled, or high requests vs. low actual usage. | Shipped (`why`, `doctor`) + `v1.0` Spot event fix + `v1.1` phantom utilization |
| **Silent provisioning loops & stuck `NodeClaim`s** | AWS re:Post, GitHub Issues | `NodePool` sets `NodeRegistrationHealthy=False` after repeated bootstrap failures, or `NodeClaim`s loop on `Launched=False` (ICE / quota), `Registered=False`, `Initialized=False`, or hang on finalizers (`deletionTimestamp != nil`). Pending pods only show generic `FailedScheduling`. | **`v1.0` (`KARP008`, `KARP009`, richer `pending`)** |
| **EKS Auto Mode & AKS NAP observability gaps** | `r/aws`, AWS re:Post, Azure GitHub | EKS Auto Mode uses `eks.amazonaws.com/v1` `NodeClass` (and exposes no Karpenter controller pod logs). AKS NAP uses `karpenter.azure.com/aksnodeclass-hash`. Hardcoding AWS `EC2NodeClass` conditions misses both. | **`v1.0` (Multi-cloud `NodeClass` & drift parity)** |
| **Silent `NodePool` limit exhaustion** | `r/kubernetes`, AWS re:Post | Teams hit `NodePool.spec.limits` (CPU/Memory) unexpectedly during traffic spikes before alarms fire. | **`v1.0` (`KARP010` proactive saturation)** |
| **Expiration cliffs & active disruption visibility** | GitHub Discussions, `r/aws` | `expireAfter` causes synchronized mass node churn ("thundering herd") after cluster upgrades or AMI rollouts; Spot interruptions and `SpotRebalanceRecommendation` events are scattered across `kubectl get events`. | **`v1.1` (Expiration cliff + disruption feed)** |

---

## 2. Already Shipped in `karplens`

Core v1 read-only diagnostic suite currently implemented in `cmd/karplens` and `internal/`:

- [x] **`why`** (`internal/analyzer/why.go`) — Explains node consolidation / disruption blockers (PDBs, `do-not-disrupt`, standalone pods, disruption budgets, `Empty`/`Underutilized` status).
- [x] **`pending`** (`internal/analyzer/why.go`) — Evaluates pending pods against `NodePool` requirements, taints, and limits to pinpoint why pods remain unscheduled.
- [x] **`drift`** (`internal/analyzer/drift.go`) — Detects drifted `NodeClaim`s / nodes, attributes drift cause (NodePool vs. NodeClass hash mismatch), and flags blocked replacements.
- [x] **`doctor` (`KARP001`–`KARP007`)** (`internal/analyzer/doctor.go`):
  - [x] `KARP001` — `NodeClass` readiness checks.
  - [x] `KARP002` — Disruption budget starvation (e.g., stuck `Deleting` nodes consuming budget slots; respects intentional `nodes: "0"` stateful locks).
  - [x] `KARP003` — Deadlocked PDBs (`disruptionsAllowed=0`) on Karpenter-managed nodes.
  - [x] `KARP004` — Underutilized nodes pinned via `karpenter.sh/do-not-disrupt`.
  - [x] `KARP005` — Non-DaemonSet pods missing CPU or memory requests.
  - [x] `KARP006` — Unschedulable pending pods with no matching `NodePool`.
  - [x] `KARP007` — Drifted `NodeClaim`s blocked from replacement.
- [x] **`cost`** (`internal/analyzer/cost.go`) — Per-node and per-pool cost breakdown, waste estimation, and savings potential.
- [x] **`top` 3-Pane Interactive TUI** (`internal/tui/`) — Bubble Tea dashboard (`Overview`, `Why`, `Drift`, `Doctor`, `Cost`) with keyboard navigation and JSON report export (`internal/tui/bundle.go`).
- [x] **`Used` / `Req` / `Lim` Metrics** (`internal/k8s/loader.go`) — Pulls live node/pod utilization via `metrics.k8s.io/v1beta1` alongside pod requests and limits.
- [x] **Multi-Cloud Dynamic Pricing** (`internal/pricing/`) — Embedded catalog (`prices_embed.json`) with dynamic refresh support (`refresh.go`) for multi-cloud instance pricing.

---

## 3. `v1.0` Must-Haves (Small, High-Impact, Zero New Deps)

Targeted upgrades before public `v1.0` launch. Every item uses existing Kubernetes API objects and zero new external dependencies.

### 3.1 Silent Provisioning Loops (`KARP008` / `KARP009` + Richer `pending`)

- [x] **`KARP008` — Unhealthy NodePool Registration (`NodeRegistrationHealthy=False`)**
  - Inspect `NodePool.status.conditions` for `type == "NodeRegistrationHealthy"` with `status == "False"`.
  - Report `FAIL` with the condition `reason` and `message` (e.g., bootstrap/kubelet join failures, broken userData, IAM/SG misconfig) so operators immediately see why Karpenter paused provisioning on a pool.
- [x] **`KARP009` — Stuck / Failed `NodeClaim` Lifecycle Detection**
  - Inspect all `NodeClaim` objects for stalled states:
    - `Launched=False` (surface Insufficient Capacity Errors / ICE, instance type / quota failures from condition message).
    - `Registered=False` (instance launched but never joined cluster — security group, VPC endpoint, or kubelet bootstrap failure).
    - `Initialized=False` (node joined but startup taint / CNI / CSI never cleared).
    - Stuck deletion: `deletionTimestamp != nil` lingering past threshold due to blocking finalizers (e.g., `karpenter.sh/termination`).
- [x] **Richer `pending` Output**
  - Correlate unschedulable pending pods with recent failed/stuck `NodeClaim` conditions and `NodePool` `NodeRegistrationHealthy=False` status.
  - Surface the *real* downstream provisioning failure reason (ICE, registration timeout, pool unhealthy) instead of only reporting static scheduling requirement mismatches.

### 3.2 EKS Auto Mode (`eks.amazonaws.com/v1` `NodeClass`) & AKS NAP Parity

- [x] **Optional `EKSNodeClassGVR` Discovery (`internal/k8s/loader.go`)**
  - Add optional GVR discovery for `eks.amazonaws.com/v1` (`nodeclasses`) alongside `karpenter.k8s.aws/v1` (`ec2nodeclasses`) and `karpenter.azure.com/v1beta1` (`aksnodeclasses`).
  - Gracefully skip any GVR not registered in the cluster (no errors on standard EKS, AKS, or Kind/KWOK clusters).
- [x] **Generic `KARP001` Condition Reporting (`internal/analyzer/doctor.go`)**
  - Refactor `KARP001` so it reports **any** `NodeClass` status condition where `status` is `False` or `Unknown` (excluding purely informational/expected states if any), rather than checking only 5 hardcoded AWS `EC2NodeClass` condition names (`SubnetsReady`, `SecurityGroupsReady`, `AMIsReady`, `InstanceProfileReady`, `Ready`).
  - Ensures full compatibility with EKS Auto Mode `NodeClass` and AKS `AKSNodeClass` conditions automatically.
- [x] **Multi-Cloud Drift Hash Attribution (`internal/analyzer/drift.go`)**
  - Add `karpenter.azure.com/aksnodeclass-hash` and `eks.amazonaws.com/nodeclass-hash` alongside `karpenter.k8s.aws/ec2nodeclass-hash` when comparing `NodeClaim` vs. `NodeClass` drift annotations.

### 3.3 Proactive `NodePool` Limit Saturation (`KARP010`)

- [x] **`KARP010` — `NodePool` Resource Limit Saturation**
  - Compare `NodePool.status.resources` (`cpu`, `memory`, and any bounded extended resource like GPUs) against `NodePool.spec.limits`.
  - Thresholds:
    - `WARN` when utilization `>= 85%` of configured limit.
    - `FAIL` when utilization `>= 95%` of configured limit.
  - Skip pools with no `spec.limits` configured (report `PASS`).

### 3.4 Real-Cluster Accuracy Catch

- [x] **Honor Karpenter `Unconsolidatable` Events (`SpotToSpotConsolidation` Disabled)**
  - Inspect recent `Unconsolidatable` Kubernetes `Event`s attached to `Node` / `NodeClaim` objects (specifically messages such as `SpotToSpotConsolidation is disabled` or explicit controller unconsolidatable reasons).
  - Prevent `why` and `cost` from falsely labelling Spot nodes as `CONSOLIDATABLE` when Karpenter's own controller has already marked them unconsolidatable under current feature gates / consolidation policy.

### 3.5 TUI Right Dossier UX Overhaul (Option C — Hybrid: `lazydocker` Sub-Tabs + `z` Full-Width Zoom)

- [x] **Right Dossier Sub-Tabs (`[Overview]` `Pods(N)` `Events(N)`)** (`internal/tui/model.go`, `internal/tui/styles.go`)
  - Solve the 25–100 pod scrolling wall by separating fixed-height summary metadata from unbounded pod/event lists:
    - **`Overview` (default, zero scroll, ~16–18 lines):** Node identity, Cost, CPU/Mem `Used/Req/Lim`, Policy/Budget, Blockers, visual Pod-Packing bar + **Top 3 heaviest/blocking pods** (`… +N more → press ] for Pods, z to zoom`), **Latest 1 event**, and Read-only Fix Hint.
    - **`Pods(N)`:** Dedicated scrollable pod list sorted **Blockers first, then heaviest CPU/Mem**; **collapse DaemonSet pods by default** (`▸ [N DaemonSet pods collapsed — press 'd' to show]`).
    - **`Events(N)`:** Dedicated deduplicated `(xN)` chronological Karpenter event timeline + Fix Hints.
  - **Keybindings:**
    - `h` / `l` (`←`/`→`): focus **NodePools ↔ Table ↔ Dossier**
    - `[` / `]`: cycle Dossier sub-tabs (**Overview ↔ Pods ↔ Events**) from *any* pane (allows keeping `Pods` open while `j`/`k`-ing down nodes)
    - `j` / `k`, `g` / `G`, `Ctrl+d` / `Ctrl+u`: scroll inside `Pods` or `Events`
    - `d`: toggle DaemonSet collapse inside `Pods`
    - `z` (or `Enter` on Dossier): toggle **full-width Zoom** (`k9s`-grade wide table: `POD | CPU (U/R/L) | MEM (U/R/L) | SHARE | STATUS`)
    - `Esc`: progressive unwind (unzoom → unfocus Dossier → clear filter)
  - **Target Layout Mockup:**
    ```text
    SPLIT MODE (Default — Overview NEVER overflows):
    ┌─ [Overview]  Pods(27)  Events(2)          [z:zoom] ─┐
    │ NodePool: spot  |  m8gd.2xlarge (spot, us-east-1b)  │
    │ Verdict:  CONSOLIDATABLE  |  Cost: $108.55/mo       │
    │ CPU: ━━━ Used 13% (1.0v) · Req 60% · Lim 569%       │
    │ MEM: ━━━ Used 27% (8.1Gi)· Req 40% · Lim 161%       │
    │ Policy: Balanced (5m) | Budget: 1/1 allowed [OK]    │
    │                                                     │
    │ Pod-Packing [━━━━━━━━━━━━━───────] 27% unused       │
    │ Top Pods (23 app + 4 ds):                           │
    │  ● analytics/scanner-worker-5f97b      13%  4.0Gi   │
    │  ● analytics/logs-consumer-748b58-2lk  10%  512Mi   │
    │  ● analytics/logs-consumer-748b58-wx4  10%  512Mi   │
    │  … +24 more pods  (press ] for Pods, z to zoom)     │
    │                                                     │
    │ Latest Event (1):                                   │
    │  • [12:10:10] Unconsolidatable: SpotToSpot... (x2)  │
    │                                                     │
    │ Fix Hint: karplens why ip-10-0-1-101.ec2.internal   │
    └─────────────────────────────────────────────────────┘

    PRESS `]` (Pods) + `z` (Zoom) → Full-width k9s-grade table:
    ┌─ Overview  [Pods(27)]  Events(1) ──── [d:DS  z:back]┐
    │ POD                      CPU (U/R/L)   MEM (U/R/L)  │
    │ ● analytics/logs-consumer 172m/750m/2v 792M/512M/1G │
    │ ...                                                 │
    │ ▸ [4 DaemonSet pods collapsed — press 'd' to show]  │
    └─────────────────────────────────────────────────────┘
    ```
- [x] **Sync TUI Refresh Timeout to `30s`** (`internal/tui/model.go`) — Bump hardcoded `15*time.Second` live-refresh timeout to `30*time.Second` to match CLI `defaultTimeout`.

### 3.6 Launch Packaging & Quality Gates

- [x] **Krew Plugin Manifest** — Add `plugins/karplens.yaml` (and release template) for `kubectl krew install karplens`.
- [x] **Read-Only RBAC Manifest** — Add `deploy/rbac-readonly.yaml` with minimal `get`/`list` `ClusterRole` (Core, `policy/v1`, `metrics.k8s.io/v1beta1`, `karpenter.sh/v1`, `karpenter.k8s.aws/v1`, `eks.amazonaws.com/v1`, `karpenter.azure.com/v1beta1`).
- [x] **Release Automation** — Add `.goreleaser.yaml` for cross-platform static binaries (`linux`/`darwin`, `amd64`/`arm64`), checksums, and Homebrew/Krew artifacts.
- [x] **GitHub Actions CI/Release** — Add `.github/workflows/ci.yml` (`go test -race`, `golangci-lint`, `govulncheck`) and `.github/workflows/release.yml`.
- [x] **Launch `README.md`** — Quickstart, TUI/CLI screenshots/examples, RBAC install snippet, `KARP001`–`KARP011` check matrix, and read-only safety guarantee.
- [x] **Security & Verification Gate** — Pass `govulncheck ./...` with zero unresolved vulnerabilities and achieve `>= 90%` edge-case test pass rate across analyzer, loader, and TUI suites.

---

## 4. `v1.1` High-Value Follow-Ups (Pulled into `v1.0`)

Post-launch enhancements pulled into `v1.0` that deepen operational foresight without breaking the read-only, zero-credential architecture:

- [x] **`expireAfter` Countdown & "Thundering Herd" Expiration Cliff Detection (`KARP011`)**
  - Calculate per-node remaining lifetime from `NodePool.spec.template.spec.expireAfter` and node creation timestamp.
  - Flag an **Expiration Cliff** when `>= 3` nodes **or** `>= 25%` of a `NodePool` (with `>= 2` nodes) are scheduled to expire within the same 24-hour window (or are already expired and stuck behind blockers).
  - Cross-check `terminationGracePeriod` against `NodePool.spec.disruption.budgets[].duration` (warn when `terminationGracePeriod` exceeds the scheduled budget window).
- [x] **Cluster-Wide `events` / Active Disruption Feed**
  - Add a dedicated `events` subcommand aggregating live Karpenter disruption signals:
    - AWS Spot 2-minute interruption notices & `SpotRebalanceRecommendation` events (`SPOT`).
    - Insufficient Capacity Error (ICE) & scheduling failure hotspots (`CAPACITY`).
    - Disruption & drain signals (`DISRUPTION`) plus mid-drain nodes currently tainted with `karpenter.sh/disrupted:NoSchedule` and their remaining non-DaemonSet pods.
- [x] **"Phantom Utilization" Callouts in `why` and `cost`**
  - Flag nodes with **high Requests (`>= 50%`)** but **low Actual Usage (`< 20%`)** via `metrics.k8s.io/v1beta1`.
  - Clearly explain to SREs *why* Karpenter will not consolidate an apparently idle node (Karpenter consolidates based on pod *requests*, not live CPU/memory usage) and surface the top over-requested workloads on that node.

---

## 5. Explicit Non-Goals / Scope-Creep Traps (SKIP)

Deliberate boundaries to preserve `karplens`'s simplicity, speed, and production trust:

- **No write / `--fix` / mutate flags**
  - `karplens` must remain 100% read-only. Operators should be able to run it against production clusters with a read-only `ClusterRole` and zero fear of unintended cordons, drains, or CRD edits.
- **No AWS/Azure SDK credentials or `pods/log` scraping**
  - Requiring cloud IAM keys breaks zero-setup ergonomics; scraping `karpenter` controller `pods/log` fails completely on managed control planes like **EKS Auto Mode** and **AKS NAP** where controller pods are hidden from the tenant cluster. Stick strictly to Kubernetes API resources and Events.
- **No full cloud billing engine (EBS, Savings Plans, Reserved Instances, Data Transfer)**
  - `cost` is a directional scheduling & waste-reduction lens, not a FinOps invoice reconciler. Leave amortized RI/SP billing to CUR / OpenCost / Kubecost.
- **No background Prometheus exporter / daemon mode**
  - `karplens` is a fast, on-demand CLI & TUI diagnostic tool, not another cluster agent to deploy, upgrade, and maintain.
- **No legacy Karpenter `v1alpha5` or `v1beta1` support**
  - Focus exclusively on `karpenter.sh/v1` (and provider v1/current NodeClasses) to keep the analyzer clean, maintainable, and aligned with upstream Karpenter.
