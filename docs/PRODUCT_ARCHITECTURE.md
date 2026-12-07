# `karplens` — Product Architecture RFC

> **Status:** Proposed  
> **Language:** Pure Go (single static binary, zero CGO)  
> **Distribution:** Standalone `karplens` binary + `kubectl karpenter` Krew plugin  
> **Target APIs:** Kubernetes `v1`, `policy/v1`, `metrics.k8s.io/v1beta1` (optional), Karpenter `karpenter.sh/v1`, `karpenter.k8s.aws/v1`

---

## 1. Design Principles

1. **Strictly Read-Only:** Never issues `POST`, `PUT`, `PATCH`, or `DELETE` to the Kubernetes API.
2. **Snapshot-Driven & Pure Analysis:** All Kubernetes API reads happen once per invocation (or per poll tick in `top`) into an immutable `ClusterSnapshot`. The `internal/analyzer` package has **zero network or `client-go` runtime side effects**, making every diagnostic rule 100% deterministic and unit-testable.
3. **Zero-Cluster First-Class `--demo` Mode:** Every subcommand (`why-not`, `pending`, `drift`, `cost`, `top`, `doctor`) supports `--demo`, loading a realistic synthetic EKS + Karpenter v1 cluster snapshot (complete with PDB-blocked consolidation, drifted AMI nodes, exhausted disruption budget, stuck pending pod, and unhealthy `EC2NodeClass`) so anyone can evaluate the tool in 5 seconds without touching a real cluster.
4. **Scriptable & Human-Friendly:** Every non-TUI command supports `-o table` (default, colorized Lipgloss tables with graceful non-TTY fallback), `-o json`, and `-o yaml`.

---

## 2. System Architecture

```mermaid
flowchart TD
    User["Operator / SRE Terminal"] --> CLI["cmd/karplens (CLI)"]

    CLI -->|"--demo flag"| Demo["internal/demo (Synthetic ClusterSnapshot)"]
    CLI -->|"Live kubeconfig"| K8s["internal/k8s (Snapshot Fetcher)"]

    K8s -->|"Typed client-go"| CoreAPI["K8s Core & Policy APIs (Nodes, Pods, PDBs, Events, Metrics)"]
    K8s -->|"Dynamic client-go"| KarpAPI["Karpenter v1 CRDs (NodePools, NodeClaims, EC2NodeClasses)"]

    Demo --> Snapshot["Immutable ClusterSnapshot"]
    K8s --> Snapshot

    Snapshot --> Analyzer["internal/analyzer (Pure Diagnostic Engine)"]
    Pricing["internal/pricing (Embedded EC2 Spot/OD Catalog)"] --> Analyzer

    Analyzer --> WhyNot["why-not (Consolidation & Blocker Graph)"]
    Analyzer --> Pending["pending (Constraint & Limit Matcher)"]
    Analyzer --> Drift["drift (Hash & AMI Diff + Rotation Blockers)"]
    Analyzer --> Cost["cost (Fleet Spend & Request Waste)"]
    Analyzer --> Doctor["doctor (NodePool & EC2NodeClass Audit)"]

    WhyNot --> Out["Table / JSON / YAML Renderer"]
    Pending --> Out
    Drift --> Out
    Cost --> Out
    Doctor --> Out

    Snapshot --> TUI["internal/tui (Bubble Tea + Lipgloss)"]
    Analyzer --> TUI
    TUI -->|"karplens top"| User
```

---

## 3. CLI Subcommand Specification

All commands work identically as `karplens <cmd>` or `kubectl karpenter <cmd>`.

### Global Flags
* `--kubeconfig <path>` / `--context <name>`: Standard `client-go` kubeconfig overrides.
* `-o, --output <table|json|yaml>`: Structured output for scripting and CI.
* `--nodepool <name>`: Filter results to a single `NodePool`.
* `--demo`: Run against the built-in synthetic Karpenter v1 cluster (ignores kubeconfig).
* `--no-color`: Disable ANSI styling (auto-disabled when stdout is not a TTY).

### Subcommands

#### 1. `karplens why-not <node-name>` *(alias: `why`)*
Answers **"Why isn't Karpenter consolidating or disrupting this node?"**
* **Flags:** `--all` (summarize blockers across all underutilized/drifted nodes instead of a single node).
* **Checks performed (ordered by severity):**
  1. **Node & NodeClaim Ownership:** Verifies `karpenter.sh/nodepool` label and maps `Node` $\leftrightarrow$ `NodeClaim` (flags unmanaged/EKS Managed Node Group nodes immediately).
  2. **Policy & Timer Check:** Inspects `NodePool.spec.disruption.consolidationPolicy` (`WhenEmpty` vs `WhenEmptyOrUnderutilized`) and whether `consolidateAfter` has elapsed since node initialization / last pod change.
  3. **Node-Level Disruption Blocks:** Checks `karpenter.sh/do-not-disrupt: "true"` annotation on `Node`/`NodeClaim` and `NodeClaim` status condition `Consolidatable`.
  4. **Pod-Level Blockers:** Scans all non-DaemonSet pods on the node for:
     * `karpenter.sh/do-not-disrupt: "true"` annotations.
     * Matching `PodDisruptionBudget`s where `status.disruptionsAllowed == 0` (prints exact `namespace/pdb-name`, `currentHealthy`, `desiredHealthy`).
     * Standalone pods (no `ownerReferences`) or local `hostPath`/non-evictable constraints.
  5. **NodePool Disruption Budget Evaluation:** Evaluates `spec.disruption.budgets` against current UTC time (`schedule` + `duration` cron windows), applicable `reasons` (`Empty`, `Underutilized`, `Drifted`, `Expired`), and currently disrupting/tainted nodes (`karpenter.sh/disrupted:NoSchedule`) to detect budget exhaustion.
  6. **Global Pending Pod Interference:** Warns if unschedulable pending pods exist in the same `NodePool` domain (which Karpenter includes in consolidation simulations).
  7. **Recent Events:** Surfaces matching `DisruptionBlocked`, `Unconsolidatable`, and `FailedDraining` events with timestamps and exact controller messages.

#### 2. `karplens pending`
Answers **"Why are these pods stuck Pending and why didn't Karpenter launch a node?"**
* **Flags:** `-n, --namespace <ns>` (default: all namespaces).
* **Checks performed:**
  1. Lists all pods with `status.phase == Pending` and `PodScheduled=False`.
  2. For each `NodePool`, evaluates compatibility:
     * `spec.template.spec.taints` vs pod `tolerations`.
     * `spec.template.spec.requirements` (arch, OS, instance family, zone, capacity-type) vs pod `nodeSelector` and `nodeAffinity`.
     * `spec.limits` (CPU, memory, GPU) vs `status.resources` + pod requests (detects limit exhaustion).
     * `NodePool` `Ready=False` or `NodeClassReady=False`.
  3. Checks in-flight `NodeClaim`s (`Launched=False` or `Registered=False`) to distinguish "no matching NodePool" from "EC2 launch/registration failing".
  4. Correlates `FailedScheduling` and `Nominated` events.

#### 3. `karplens drift`
Answers **"Which nodes are drifted, what exactly changed, and what's blocking replacement?"**
* **Checks performed:**
  1. Identifies all `NodeClaim`s with condition `Drifted=True` OR mismatched `karpenter.sh/nodepool-hash` / `karpenter.k8s.aws/ec2nodeclass-hash` annotations against their parent `NodePool` / `EC2NodeClass`.
  2. Classifies drift source:
     * `NodePool` template drift (hash mismatch on `karpenter.sh/nodepool-hash`).
     * `EC2NodeClass` static drift (hash mismatch on `karpenter.k8s.aws/ec2nodeclass-hash`).
     * `AMI` dynamic drift (`NodeClaim.status.imageID` not present in `EC2NodeClass.status.amis`).
  3. Reports whether replacement is actively draining (`karpenter.sh/disrupted:NoSchedule`) or blocked (reusing the `why-not` PDB & `Drifted`-reason disruption budget analyzer).

#### 4. `karplens cost`
Answers **"What is our Karpenter fleet costing right now, and where is waste concentrated?"**
* **Flags:** `--by <nodepool|instance-type|capacity-type|zone>` (default: `nodepool`), `--region <aws-region>` (auto-detected from `topology.kubernetes.io/region` node label).
* **Checks performed:**
  1. Computes hourly & projected monthly cost per node using the embedded AWS EC2 On-Demand / Spot reference catalog (`internal/pricing`).
  2. Calculates **Request Utilization** (Pod requests / Node allocatable) and **Idle Waste ($/mo)**; if `metrics-server` (`NodeMetrics`) is reachable, also displays **Actual Utilization** side-by-side to expose over-requested pods.
  3. Breaks down Spot vs On-Demand ratio and highlights top 5 lowest-utilization nodes with their `why-not` blocker summary (turning cost visibility into actionable savings).

#### 5. `karplens top`
Interactive **Bubble Tea + Lipgloss** live TUI dashboard.
* **Layout:**
  * **Header bar:** Cluster context (or `DEMO MODE`), total nodes, Spot/OD split, est. hourly/monthly spend, pending pods count, drifted count, blocked count.
  * **Main table:** Karpenter nodes with columns: `NODE`, `NODEPOOL`, `INSTANCE`, `CAP`, `CPU REQ%`, `MEM REQ%`, `STATE` (`Healthy`, `Drifted`, `Blocked`, `Draining`, `Unregistered`), `BLOCKER SUMMARY`, `$/HR`.
  * **Keybindings:** `↑/↓` select node, `Enter` drill into live `why-not` detail pane, `p` pending pods tab, `d` drift tab, `f` filter by NodePool, `r` force refresh, `q` quit.
* **Refresh model:** Non-blocking ticker (default `5s`, configurable via `--interval`) fetching snapshots via goroutine `tea.Cmd`.

#### 6. `karplens doctor`
Answers **"Is my Karpenter v1 setup healthy, or are there silent misconfigurations?"**
* **Checks performed:**
  1. **CRD Presence & Version:** Verifies `karpenter.sh/v1` and `karpenter.k8s.aws/v1` are installed.
  2. **`EC2NodeClass` Conditions Audit:** Checks `Ready`, `SubnetsReady`, `SecurityGroupsReady`, `InstanceProfileReady`, `AMIsReady`, `ValidationSucceeded`, and `PlacementGroupReady` (if configured).
  3. **`NodePool` Health Audit:** Checks `Ready`, `NodeClassReady`, `ValidationSucceeded`, and **`NodeRegistrationHealthy`** (catching the "Green NodePool" silent boot-loop).
  4. **Disruption Budget Sanity Checks:** Flags budgets with `nodes: "0"` without a schedule (permanent freeze), invalid/unmatched reasons, or `WhenEmptyOrUnderutilized` paired with `consolidateAfter: 0s` on pools hosting batch workloads.
  5. **Orphan / Stuck `NodeClaim`s:** Flags `NodeClaim`s stuck in `Launched=True, Registered=False` or `Initialized=False` past threshold (>5m), or stuck with `DeletionTimestamp` set (>10m).

---

## 4. Clean Go Package Layout

```text
karplens/
├── cmd/
│   └── karplens/                # main.go + CLI root & subcommand wiring (why, pending, drift, cost, events, top, doctor)
├── internal/
│   ├── k8s/                     # client-go typed + dynamic.Interface snapshot fetcher (parallel errgroup)
│   │   ├── client.go            # RESTConfig loader, GVR definitions for karpenter.sh/v1 & karpenter.k8s.aws/v1
│   │   ├── snapshot.go          # Immutable ClusterSnapshot struct & concurrent FetchSnapshot(ctx)
│   │   └── parse.go             # Unstructured -> lean internal Karpenter v1 structs (no heavy karpenter Go dep bloat)
│   ├── analyzer/                # Pure, deterministic diagnostic engine (zero network/k8s client imports)
│   │   ├── whynot.go            # Consolidation, PDB, annotation, timer, event & blocker correlator
│   │   ├── budget.go            # NodePool disruption budget parser, cron schedule/duration evaluator, slot counter
│   │   ├── pending.go           # Pending pod vs NodePool requirement/taint/limit matcher
│   │   ├── drift.go             # Hash & AMI drift classifier + rotation blocker check
│   │   ├── cost.go              # Fleet cost & request/actual utilization calculator
│   │   └── doctor.go            # NodePool, EC2NodeClass & NodeClaim health auditor
│   ├── pricing/                 # Embedded static AWS EC2 On-Demand/Spot hourly rate catalog + region lookup
│   ├── tui/                     # Bubble Tea model, Lipgloss styles, table & why-not detail drill-down
│   ├── render/                  # Table / JSON / YAML output formatters
│   └── demo/                    # Deterministic synthetic ClusterSnapshot generator for --demo & tests
├── deploy/
│   └── clusterrole-readonly.yaml # Least-privilege read-only RBAC manifest
├── plugins/
│   └── karpenter.yaml           # Krew plugin manifest template
├── docs/
│   ├── PAIN_POINTS_AND_RESEARCH.md
│   ├── PRODUCT_ARCHITECTURE.md
│   └── ROADMAP.md
├── .goreleaser.yaml
├── go.mod
└── Makefile
```

> **Why `dynamic.Interface` + lean internal structs instead of importing `sigs.k8s.io/karpenter`?**  
> Importing upstream `sigs.k8s.io/karpenter` + `aws/karpenter-provider-aws` drags in hundreds of controller-runtime, AWS SDK v2, and cloud-provider transitive dependencies, bloating binary size and causing frequent `go.mod` version conflicts with `client-go`. Using `k8s.io/client-go/dynamic` with a small, strictly typed `internal/k8s/parse.go` decoder keeps the binary small (~15–20 MB), fast to compile, and resilient across minor Karpenter v1.x patch releases.

---

## 5. Exact Karpenter v1 CRD Fields & Conditions Inspected

### 5.1 `NodePool` (`karpenter.sh/v1`, GVR: `nodepools`)
* **Metadata:** `name`, annotations `karpenter.sh/nodepool-hash`, `karpenter.sh/nodepool-hash-version`.
* **Spec:**
  * `spec.template.spec.nodeClassRef` (`group`, `kind`, `name`)
  * `spec.template.spec.requirements[]` (`key`, `operator`, `values`)
  * `spec.template.spec.taints[]`, `spec.template.spec.startupTaints[]`
  * `spec.template.spec.expireAfter`
  * `spec.disruption.consolidationPolicy` (`WhenEmpty` | `WhenEmptyOrUnderutilized`)
  * `spec.disruption.consolidateAfter` (duration string)
  * `spec.disruption.budgets[]` (`nodes`, `schedule`, `duration`, `reasons[]`: `Empty`, `Underutilized`, `Drifted`, `Expired`)
  * `spec.limits` (`cpu`, `memory`, extended resources)
  * `spec.weight`
* **Status:**
  * `status.resources` (current provisioned usage vs `spec.limits`)
  * `status.conditions[]`: `Ready`, `NodeClassReady`, `ValidationSucceeded`, `NodeRegistrationHealthy`

### 5.2 `NodeClaim` (`karpenter.sh/v1`, GVR: `nodeclaims`)
* **Metadata:** `name`, `creationTimestamp`, `deletionTimestamp`, labels (`karpenter.sh/nodepool`, `node.kubernetes.io/instance-type`, `karpenter.sh/capacity-type`, `topology.kubernetes.io/zone`), annotations (`karpenter.sh/nodepool-hash`, `karpenter.sh/nodepool-hash-version`, `karpenter.k8s.aws/ec2nodeclass-hash`, `karpenter.k8s.aws/ec2nodeclass-hash-version`, `karpenter.sh/do-not-disrupt`).
* **Status:**
  * `status.nodeName`, `status.providerID`, `status.imageID`, `status.capacity`, `status.allocatable`
  * `status.conditions[]`: `Launched`, `Registered`, `Initialized`, `Drifted`, `Consolidatable`, `Ready`

### 5.3 `EC2NodeClass` (`karpenter.k8s.aws/v1`, GVR: `ec2nodeclasses`)
* **Metadata:** `name`, annotations `karpenter.k8s.aws/ec2nodeclass-hash`, `karpenter.k8s.aws/ec2nodeclass-hash-version`.
* **Spec:** `spec.amiFamily`, `spec.amiSelectorTerms`, `spec.subnetSelectorTerms`, `spec.securityGroupSelectorTerms`, `spec.role` / `spec.instanceProfile`.
* **Status:**
  * `status.amis[]` (`id`, `name`, `requirements`)
  * `status.subnets[]`, `status.securityGroups[]`, `status.instanceProfile`
  * `status.conditions[]`: `Ready`, `SubnetsReady`, `SecurityGroupsReady`, `InstanceProfileReady`, `AMIsReady`, `ValidationSucceeded`, `PlacementGroupReady`

### 5.4 Core & Policy Resources Inspected
* **`Node` (`v1`):** `spec.taints` (`karpenter.sh/disrupted:NoSchedule`, `karpenter.sh/unregistered:NoExecute`), `spec.unschedulable`, `metadata.labels`, `metadata.annotations` (`karpenter.sh/do-not-disrupt`), `status.allocatable`, `status.conditions[type=Ready]`.
* **`Pod` (`v1`):** `spec.nodeName`, `spec.containers[].resources.requests`, `spec.tolerations`, `spec.nodeSelector`, `spec.affinity`, `spec.topologySpreadConstraints`, `metadata.ownerReferences`, `metadata.annotations` (`karpenter.sh/do-not-disrupt`), `status.phase`, `status.conditions[type=PodScheduled]`.
* **`PodDisruptionBudget` (`policy/v1`):** `spec.selector`, `spec.minAvailable`, `spec.maxUnavailable`, `status.disruptionsAllowed`, `status.currentHealthy`, `status.desiredHealthy`.
* **`Event` (`v1`):** Filtered by `involvedObject.kind` (`Node`, `NodeClaim`, `Pod`, `NodePool`) and reasons: `DisruptionBlocked`, `Unconsolidatable`, `FailedDraining`, `FailedScheduling`, `Nominated`, `Evicted`.
* **`NodeMetrics` (`metrics.k8s.io/v1beta1`, optional):** `usage.cpu`, `usage.memory` (silently skipped if `metrics-server` is not installed).

---

## 6. Least-Privilege Read-Only RBAC (`ClusterRole`)

Operators can grant `karplens` access using this strictly read-only `ClusterRole` (note: **no `pods/log`, no `secrets`, no `exec`, no write verbs**):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: karplens-readonly
  labels:
    app.kubernetes.io/name: karplens
rules:
  - apiGroups: [""]
    resources:
      - nodes
      - pods
      - events
    verbs: ["get", "list"]
  - apiGroups: ["policy"]
    resources:
      - poddisruptionbudgets
    verbs: ["get", "list"]
  - apiGroups: ["karpenter.sh"]
    resources:
      - nodepools
      - nodeclaims
    verbs: ["get", "list"]
  - apiGroups: ["karpenter.k8s.aws"]
    resources:
      - ec2nodeclasses
    verbs: ["get", "list"]
  - apiGroups: ["metrics.k8s.io"]
    resources:
      - nodes
    verbs: ["get", "list"]
```

---

## 7. Performance & Reliability Targets

* **Snapshot latency:** `< 1.5s` on a 500-node / 10,000-pod cluster via parallel `errgroup` list calls with `ResourceVersion="0"` (served from API server watch cache when acceptable, configurable via `--live-quorum`).
* **Graceful degradation:** If `metrics.k8s.io` is absent or RBAC-denied, `cost` and `top` fall back cleanly to request-based utilization with an inline info note. If `karpenter.k8s.aws/v1` is absent (e.g., Azure AKS NAP / non-AWS Karpenter), `karplens` still runs core `karpenter.sh/v1` checks and skips AWS-specific `EC2NodeClass` checks gracefully.
