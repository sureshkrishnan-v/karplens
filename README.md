<div align="center">

<h1>karplens</h1>

<p><strong>Read-only Karpenter v1 debugger, drift analyzer, and FinOps cockpit for AWS EKS, EKS Auto Mode, and AKS NAP.</strong></p>

<p>
  <a href="https://github.com/sureshkrishnan-v/karplens/actions/workflows/ci.yml"><img src="https://github.com/sureshkrishnan-v/karplens/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/sureshkrishnan-v/karplens/releases"><img src="https://img.shields.io/github/v/release/sureshkrishnan-v/karplens" alt="Latest Release" /></a>
  <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.25+" /></a>
  <a href="https://karpenter.sh/"><img src="https://img.shields.io/badge/Karpenter-v1-326CE5?logo=kubernetes&logoColor=white" alt="Karpenter v1" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-green.svg" alt="License: MIT" /></a>
</p>

<p>
  <a href="#30-second-quickstart">Quickstart</a> ·
  <a href="#why-karplens">Why karplens</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#interactive-tui-karplens-top">TUI Keybindings</a> ·
  <a href="#doctor-checks-karp001karp011">Doctor Checks</a> ·
  <a href="#installation">Install</a> ·
  <a href="#read-only-rbac">RBAC</a>
</p>

</div>

---

<p align="center">
  <img src="docs/screenshots/top-overview.png" alt="karplens top — 3-pane Karpenter v1 cockpit (NodePools, Nodes, Overview Dossier)" width="100%" />
</p>

| Zoomed Pod Packing (`l` → `z` → `]`) | What-If Savings Simulator (`w`) | Doctor Health Checks (`4`) |
| :---: | :---: | :---: |
| <img src="docs/screenshots/top-pods-zoom.png" alt="Zoomed Dossier Pods Table" /> | <img src="docs/screenshots/top-whatif.png" alt="What-If Consolidation Savings Simulator" /> | <img src="docs/screenshots/top-doctor.png" alt="Doctor KARP001-KARP011 Tab" /> |

- **Zero Controller Logs**: Correlates `Node`, `NodeClaim`, `NodePool`, `NodeClass`, `Pod`, `PDB`, `Event`, and `metrics.k8s.io` via standard Kubernetes `get`/`list` calls.
- **Zero Cluster Mutations**: 100% read-only; no cloud IAM credentials required.
- **Instant Root Cause**: Pinpoints consolidation blockers, `Pending` pod rejections, drift rotation locks, and trapped monthly spend.

---

## See It in Action

```text
$ karplens why --demo ip-10-0-1-101.ec2.internal
Node:        ip-10-0-1-101.ec2.internal
NodeClaim:   default-101
NodePool:    default
Instance:    m6i.xlarge (on-demand, us-east-1a)
State:       Underutilized
Verdict:     BLOCKED
CPU:         Used 6.1% (240m) | Req 12.8% (500m) | Lim 51.0% (2000m) / 3920m
Memory:      Used 7.8% (1.2Gi) | Req 10.8% (1.6Gi) | Lim 21.7% (3.2Gi) / 15.0Gi
Policy:      WhenEmptyOrUnderutilized (consolidateAfter=30s, elapsed=true)
Expires:     in 29d22h (2026-07-15T12:30:00Z)
Budget:      1/2 allowed (1 NotReady) for Underutilized

Blocking Pods:
  POD                              REASONS
  payments/ledger-db-0             PDB payments/ledger-db-pdb blocks eviction (disruptionsAllowed=0, healthy=1/1)
  payments/settlement-worker-84c9  annotation karpenter.sh/do-not-disrupt=true

DaemonSet Pods (informational, non-blocking): kube-system/aws-node-101

Recent Karpenter Events:
  - [2026-06-15T14:28:00Z] DisruptionBlocked: Cannot disrupt Node: Pod "payments/ledger-db-0" has blocking PDB "payments/ledger-db-pdb"; Pod "payments/settlement-worker-84c9" has "karpenter.sh/do-not-disrupt" annotation
```

<details>
<summary>Sample <code>karplens doctor --demo</code> output (KARP001–KARP011)</summary>

```text
STATUS  ID       TITLE                                       MESSAGE                                                                                            HINT
[PASS]  KARP001  NodeClass readiness                         all 2 NodeClass(es) report healthy readiness conditions                                            -
[FAIL]  KARP002  NodePool disruption budget starvation       1 NodePool(s) have effective disruption budget reduced to 0 by NotReady/Deleting nodes             investigate or remove stuck NotReady/Deleting nodes, or widen NodePool spec.disruption.budgets
[WARN]  KARP003  PDB evictions deadlocked                    1 PodDisruptionBudget(s) have disruptionsAllowed=0 matching pods on Karpenter nodes                review PDB minAvailable/maxUnavailable settings or increase replica count above desiredHealthy to unblock evictions
[WARN]  KARP004  do-not-disrupt pinning underutilized nodes  1 underutilized Karpenter node(s) pinned by karpenter.sh/do-not-disrupt=true                       remove karpenter.sh/do-not-disrupt=true where safe or rely on NodePool disruption budgets instead
[PASS]  KARP005  Pods missing CPU or memory requests         all non-DaemonSet pods on Karpenter nodes specify CPU and memory requests                          -
[FAIL]  KARP006  Unschedulable Pending pods                  2 Pending pod(s) rejected by all NodePools                                                         run 'karplens pending' to inspect NodePool taint, requirement, and limit rejections
[WARN]  KARP007  Drifted NodeClaims stuck behind blockers    1 drifted NodeClaim(s) are blocked from rotating                                                   run 'karplens drift' or 'karplens why <node>' to inspect and clear rotation blockers
[PASS]  KARP008  NodePool registration health                all 2 NodePool(s) report healthy node registration                                                 -
[PASS]  KARP009  Stuck or failed NodeClaims                  all 6 NodeClaim(s) are healthy and not stuck in launch, registration, initialization, or deletion  -
[WARN]  KARP010  NodePool resource limit saturation          1 NodePool(s) are at or above 85% of configured resource limits                                    raise NodePool spec.limits or rebalance workloads before provisioning hits a hard ceiling
[WARN]  KARP011  Expiration cliffs & grace period conflicts  1 expiration cliff or grace period conflict warning(s) detected                                    stagger node replacements or tune expireAfter/terminationGracePeriod and scheduled disruption budget durations

Summary: 4 PASS, 5 WARN, 2 FAIL
```

</details>

---

## Why `karplens`?

| Capability | `karplens` | `kubectl` + controller logs | `eks-node-viewer` | `kubectl-consolidation` |
| :--- | :---: | :---: | :---: | :---: |
| Works without controller logs (EKS Auto Mode / AKS NAP) | Yes | No | Yes | Partial |
| Exact consolidation blockers (`why <node>`) | Yes | Manual | No | Yes |
| Pending pod matcher across all `NodePool`s | Yes | Manual | No | No |
| Drift correlation (`NodeClaim` vs `NodePool` / `NodeClass`) | Yes | Manual | No | No |
| Automated `KARP001–KARP011` health checks + CI exit code | Yes | No | No | No |
| `Used / Req / Lim` node & pod metrics | Yes | Partial | Req only | No |
| Spot/On-Demand FinOps & What-If savings TUI | Yes | No | Partial | No |
| 100% Read-Only (`get` / `list` only) | Yes | Yes | Yes | Yes |

---

## 30-Second Quickstart

- **Built-in Demo**: Run with `--demo` (zero kubeconfig required).
- **Live Cluster**: Omit `--demo` to use active kubeconfig, or pass `--kubeconfig` / `--context`.

```bash
# 1. Launch the interactive 3-pane FinOps & diagnostics TUI
karplens top --demo

# 2. Run KARP001–KARP011 health checks (exits 1 on FAIL for CI gates)
karplens doctor --demo

# 3. Explain why a node isn't consolidating or why a pod is Pending
karplens why --demo ip-10-0-1-101.ec2.internal
```

<details>
<summary>All 9 CLI commands &amp; scripting flags (<code>-o json</code>)</summary>

| Command | Purpose |
| :--- | :--- |
| `karplens top [--demo]` | Launch the interactive 3-pane FinOps & diagnostics TUI (`--no-tui` for static summary) |
| `karplens doctor [--demo]` | Run `KARP001–KARP011` cluster health checks (exits `1` on `FAIL`) |
| `karplens why [--demo] <node \| ns/pod>` | Explain consolidation blockers for a node or `NodePool` rejections for a `Pending` pod |
| `karplens pending [--demo]` | Diagnose all `Pending` pods against every `NodePool` |
| `karplens drift [--demo]` | Inspect drifted `NodeClaim`s and rotation blockers |
| `karplens cost [--demo]` | Estimate Karpenter compute spend, Spot mix, and blocked consolidation savings |
| `karplens events [--demo]` | Inspect cluster-wide Spot, capacity, disruption events, and mid-drain nodes |
| `karplens pricing` | Inspect or refresh the local multi-cloud (AWS & Azure) instance pricing cache |
| `karplens version` | Print version, commit, and build metadata |

- **JSON Output**: Pass `-o json` on all diagnostic commands for scripting and CI pipelines.

</details>

---

## Architecture

```mermaid
flowchart LR
  subgraph K8s["Read-Only Kubernetes API (get / list)"]
    Core["Nodes, Pods, PDBs, Events"]
    Metrics["metrics.k8s.io"]
    CRDs["NodePools, NodeClaims, EC2NodeClass / NodeClass / AKSNodeClass"]
  end

  subgraph Engine["karplens Core"]
    Loader["Parallel Snapshot Loader"]
    Analyzer["Blocker, Drift, Pending & KARP001–011 Analyzer"]
    Pricing["Embedded + Cached Multi-Cloud Pricing"]
  end

  subgraph UI["Interfaces"]
    CLI["CLI & -o json Pipelines"]
    TUI["3-Pane top TUI + What-If Simulator"]
  end

  Core --> Loader
  Metrics --> Loader
  CRDs --> Loader
  Loader --> Analyzer
  Pricing --> Analyzer
  Analyzer --> CLI
  Analyzer --> TUI
```

---

## Interactive TUI (`karplens top`)

- **3-Pane Cockpit**: **NodePools** sidebar · **Main** table (`Nodes` / `Pending` / `Drift` / `Doctor` / `Events`) · **Dossier** (`Overview` / `Pods` / `Events`).
- **What-If Simulator**: Toggle blocker fixes (`w`) to project monthly spend savings.

### Keybindings

| Key | Action |
| :--- | :--- |
| `1`–`5` / `Tab` / `Shift+Tab` | Switch Main tabs (`Nodes`, `Pending`, `Drift`, `Doctor`, `Events`) |
| `h` / `l` (or `←` / `→`) | Switch focus between `NodePools ↔ Main ↔ Dossier` panes |
| `j` / `k` (or `↑` / `↓`) | Move cursor (`NodePools` / `Main`) or scroll line-by-line (`Dossier`) |
| `[` / `]` | Cycle Dossier sub-tabs (`Overview`, `Pods`, `Events`); `←`/`→`/`1`–`3` also work when zoomed |
| `d` | Toggle DaemonSet pods in Dossier `Pods` sub-tab (jumps to `Pods` if on `Overview`) |
| `z` / `Enter` | Toggle full-width Zoom on the active pane (`Main` or `Dossier`) / open `Dossier` |
| `y` | Yank diagnostic `RUN` command to clipboard (OSC 52 + native clipboard fallback) |
| Mouse drag / `--mouse` | Plain terminal drag-to-copy is enabled by default; pass `--mouse` for click & scroll wheel |
| `w` | Open the Interactive What-If Consolidation Savings Simulator |
| `s` / `S` | Cycle sort column / flip ascending or descending order |
| `/` | Live filter across the active tab (supports `pool:<name>` prefix) |
| `J` | Toggle between formatted Visual Dossier and raw indented JSON |
| `e` | Export the full diagnostic snapshot bundle to a `0600` JSON file |
| `g` / `G` / `Ctrl+d` / `Ctrl+u` | Jump to top/bottom or half-page scroll in the focused pane |
| `r` / `Space` | Manual snapshot refresh / pause or resume live auto-refresh |
| `Esc` | Progressive unwind: `Unzoom → close JSON → clear filter → reset pool → unfocus Dossier` |
| `?` / `q` | Toggle help overlay / quit `karplens top` |

---

## Doctor Checks (`KARP001`–`KARP011`)

- **Deterministic & CI-Ready**: Exits `1` when any check reports `FAIL`.

| ID | Check | What It Detects |
| :--- | :--- | :--- |
| `KARP001` | NodeClass readiness | Any `EC2NodeClass` (AWS), `NodeClass` (EKS Auto Mode), or `AKSNodeClass` (AKS NAP) with a `False` or `Unknown` readiness condition |
| `KARP002` | Disruption budget starvation | `NodePool` disruption budgets reduced to `0` allowed disruptions by `NotReady`/`Deleting` nodes (`BUDGET_STARVED`) or locked by schedule (`BUDGET_LOCKED`) |
| `KARP003` | Deadlocked PDBs | `PodDisruptionBudget` objects matching pods on Karpenter nodes with `disruptionsAllowed == 0` |
| `KARP004` | Pinned underutilized nodes | Underutilized Karpenter nodes pinned by `karpenter.sh/do-not-disrupt=true` (node or pod) |
| `KARP005` | Missing pod resource requests | Non-DaemonSet pods on Karpenter nodes with containers missing CPU or memory requests |
| `KARP006` | Unschedulable Pending pods | `Pending` pods that cannot be provisioned by any `NodePool` (with per-pool rejection reasons) |
| `KARP007` | Drifted nodes blocked from rotation | Drifted `NodeClaim`s unable to rotate due to PDBs, `do-not-disrupt`, or budget starvation |
| `KARP008` | Unhealthy NodePool registration | `NodePool` objects reporting `NodeRegistrationHealthy=False` after repeated node bootstrap/join failures |
| `KARP009` | Stuck / failed NodeClaims | `NodeClaim`s stalled on `Launched=False` (ICE/quota), `Registered=False`, `Initialized=False`, or stuck in deletion (`deletionTimestamp` + finalizers) |
| `KARP010` | NodePool limit saturation | `NodePool.status.resources` approaching `spec.limits` (`WARN` at `>= 85%`, `FAIL` at `>= 95%`) |
| `KARP011` | Expiration cliffs & grace period conflicts | Synchronized `expireAfter` cliffs (`>= 3` nodes or `>= 25%` of pool within 24h), expired nodes stuck behind blockers, or `terminationGracePeriod` exceeding scheduled budget `duration` |

---

## Installation

### Go Install (Go 1.25+)

```bash
go install github.com/sureshkrishnan-v/karplens/cmd/karplens@latest
```

### GitHub Releases (Static Binaries)

- **Multi-Arch**: `linux`/`darwin` (`amd64`/`arm64`) + `checksums.txt` on [GitHub Releases](https://github.com/sureshkrishnan-v/karplens/releases).

```bash
# Example: Linux amd64
curl -sSfL https://github.com/sureshkrishnan-v/karplens/releases/latest/download/karplens_1.0.0_linux_amd64.tar.gz | tar -xz
sudo mv karplens /usr/local/bin/karplens
```

### Krew (`kubectl karplens`)

- **Plugin Manifest**: [`plugins/karplens.yaml`](plugins/karplens.yaml)

```bash
kubectl krew install karplens
kubectl karplens doctor
```

### Homebrew

```bash
brew install sureshkrishnan-v/tap/karplens
```

### Build from Source

```bash
git clone https://github.com/sureshkrishnan-v/karplens.git
cd karplens
make build
./bin/karplens version
```

---

## Read-Only RBAC

- **Permissions**: `get` and `list` only across Core, `policy`, `metrics.k8s.io`, and Karpenter CRDs (`karpenter.sh`, `karpenter.k8s.aws`, `eks.amazonaws.com`, `karpenter.azure.com`).
- **Manifest**: [`deploy/rbac-readonly.yaml`](deploy/rbac-readonly.yaml) (includes `ClusterRole` + commented `ClusterRoleBinding`).

```bash
kubectl apply -f deploy/rbac-readonly.yaml
```

---

## Pricing Data

- **Offline-First**: Embedded AWS & Azure pricing catalog (pass `--offline` to disable background refresh).

```bash
karplens pricing
karplens pricing --instance m6i.xlarge
karplens pricing --update --provider aws --region us-east-1
```

---

## License

MIT — see [`LICENSE`](LICENSE).
