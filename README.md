# `karplens` — Read-Only Karpenter v1 Debugger, Drift Analyzer & FinOps Cockpit

`karplens` is a single-binary, read-only CLI and interactive terminal UI for diagnosing Karpenter v1 clusters. It works on **AWS EKS**, **EKS Auto Mode**, **Azure AKS NAP**, and any self-hosted Karpenter v1 cluster using standard Kubernetes API `get`/`list` calls—no Karpenter controller logs, no cloud IAM credentials, and zero cluster mutations.

## Why `karplens`?

Debugging Karpenter in production usually means stitching together `Node`, `NodeClaim`, `NodePool`, `EC2NodeClass`/`NodeClass`/`AKSNodeClass`, `Pod`, `PodDisruptionBudget`, `Event`, and `metrics.k8s.io` objects by hand. `karplens` loads a single read-only snapshot of those resources and answers:

- **Why isn't this node consolidating or rotating?** (`do-not-disrupt` annotations, PDB deadlocks with `disruptionsAllowed=0`, standalone pods, `emptyDir` local storage, `consolidateAfter` windows, or `BUDGET_STARVED`/`BUDGET_LOCKED` disruption budgets)
- **Why is this pod stuck `Pending`?** (evaluates every `NodePool` for requirements, taints/tolerations, limits, and `NodeClass` readiness)
- **Which nodes are drifted, and what is blocking rotation?** (compares `NodeClaim` vs. `NodePool` and AWS/EKS Auto Mode/AKS `NodeClass` hashes)
- **What is Karpenter costing us, and how much is blocked by consolidation blockers?** (per-pool and per-node hourly/monthly estimates, Spot mix, `Used / Req / Lim` utilization, and an interactive What-If savings simulator)

---

## Quickstart

Try the built-in synthetic Karpenter v1 cluster with zero kubeconfig required:

```bash
# Launch the interactive FinOps & diagnostics TUI
karplens top --demo

# Static (non-interactive) FinOps & diagnostics summary
karplens top --demo --no-tui

# Run KARP001-KARP011 cluster health checks (exits 1 on FAIL)
karplens doctor --demo

# Streamline cluster-wide Spot, capacity, disruption events & mid-drain nodes
karplens events --demo

# Explain why a specific node is not consolidating or why a pod is Pending
karplens why --demo ip-10-0-1-101.ec2.internal
karplens why --demo ml/gpu-trainer-0

# Diagnose all Pending pods against every Karpenter NodePool
karplens pending --demo

# Inspect drifted NodeClaims and rotation blockers
karplens drift --demo

# Estimate Karpenter compute spend, Spot mix, and blocked consolidation savings
karplens cost --demo

# Inspect or refresh the local multi-cloud instance pricing cache
karplens pricing --instance m6i.xlarge
```

Remove `--demo` to run against your active kubeconfig context (or pass `--kubeconfig` and `--context`). All CLI commands support `-o json` for scripting and CI pipelines.

---

## Installation

### Go Install (Go 1.25+)

```bash
go install github.com/sureshkrishnan-v/karplens/cmd/karplens@latest
```

### GitHub Releases (Static Binaries)

Download prebuilt static binaries (`linux`/`darwin`, `amd64`/`arm64`) and `checksums.txt` from [GitHub Releases](https://github.com/sureshkrishnan-v/karplens/releases):

```bash
# Example: Linux amd64
curl -sSfL https://github.com/sureshkrishnan-v/karplens/releases/latest/download/karplens_1.0.0_linux_amd64.tar.gz | tar -xz
sudo mv karplens /usr/local/bin/karplens
```

### Krew (`kubectl karplens`)

Install via Krew (manifest in [`plugins/karplens.yaml`](plugins/karplens.yaml)):

```bash
kubectl krew install karplens
kubectl karplens doctor
```

### Homebrew

If you maintain or tap the Homebrew formula for `karplens`, install via:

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

## Doctor Checks (`KARP001`–`KARP011`)

`karplens doctor` runs deterministic, read-only health checks and exits with status `1` if any check reports `FAIL` (suitable for CI/CD gates and cron checks).

| ID | Check | What It Detects |
| :--- | :--- | :--- |
| `KARP001` | NodeClass readiness | Any `EC2NodeClass` (AWS), `NodeClass` (EKS Auto Mode), or `AKSNodeClass` (AKS NAP) with a `False` or `Unknown` status condition |
| `KARP002` | Disruption budget starvation | `NodePool` disruption budgets evaluating to `0` allowed disruptions (`BUDGET_STARVED`) or actively locked by schedule (`BUDGET_LOCKED`) |
| `KARP003` | Deadlocked PDBs | `PodDisruptionBudget` objects matching pods on Karpenter nodes with `disruptionsAllowed == 0` |
| `KARP004` | Pinned underutilized nodes | Underutilized Karpenter nodes pinned by `karpenter.sh/do-not-disrupt=true` (node or pod) |
| `KARP005` | Missing pod resource requests | Non-DaemonSet pods on Karpenter nodes with containers missing CPU or memory requests |
| `KARP006` | Unschedulable Pending pods | Pending pods that cannot be provisioned by any `NodePool` (with per-pool rejection reasons) |
| `KARP007` | Drifted nodes blocked from rotation | Drifted `NodeClaim`s unable to rotate due to PDBs, `do-not-disrupt`, or budget starvation |
| `KARP008` | Unhealthy NodePool registration | `NodePool` objects reporting `NodeRegistrationHealthy=False` after repeated node bootstrap/join failures |
| `KARP009` | Stuck / failed NodeClaims | `NodeClaim`s stalled on `Launched=False` (ICE/quota), `Registered=False`, `Initialized=False`, or stuck in deletion (`deletionTimestamp` + finalizers) |
| `KARP010` | NodePool limit saturation | `NodePool.status.resources` approaching `spec.limits` (`WARN` at `>= 85%`, `FAIL` at `>= 95%`) |
| `KARP011` | Expiration cliffs & grace period conflicts | Synchronized `expireAfter` cliffs (`>= 3` nodes or `>= 25%` of pool within 24h), expired nodes stuck behind blockers, or `terminationGracePeriod` exceeding scheduled disruption budget `duration` |

---

## Interactive TUI (`karplens top`)

`karplens top` provides a `lazygit`-style three-pane cockpit (**NodePools** sidebar, **Main** table with `Nodes` / `Pending` / `Drift` / `Doctor` tabs, and a **Dossier** inspection pane) plus an interactive **What-If Consolidation Savings Simulator**.

### Keybindings

| Key | Action |
| :--- | :--- |
| `h` / `l` (or `←` / `→`) | Switch focus between NodePools, Main Table, and Dossier panes |
| `j` / `k` (or `↑` / `↓`) | Move selection cursor (NodePools/Main) or scroll line-by-line (Dossier) |
| `[` / `]` | Quick-scroll the Dossier pane from any focused pane |
| `d` | Toggle the Dossier pane visibility |
| `z` | Toggle fullscreen zoomed Dossier view |
| `w` | Open the Interactive What-If Consolidation Savings Simulator |
| `s` / `S` | Cycle sort column / toggle ascending or descending order |
| `/` | Live filter across the active tab (supports `pool:<name>` prefix) |
| `J` | Toggle between formatted Dossier view and raw indented JSON |
| `e` | Export the full diagnostic snapshot bundle to a `0600` JSON file |
| `1`–`4` / `Tab` / `Shift+Tab` | Switch tabs (`Nodes`, `Pending`, `Drift`, `Doctor`) |
| `g` / `G` / `Ctrl+d` / `Ctrl+u` | Jump to top/bottom or half-page scroll in the focused pane |
| `r` / `Space` | Manual snapshot refresh / pause or resume live auto-refresh |
| `Esc` | Unzoom / close JSON / clear filter / reset pool selection / focus Main |
| `?` / `q` | Toggle help overlay / quit `karplens top` |

---

## Read-Only RBAC

`karplens` never creates, patches, updates, or deletes Kubernetes objects. It only issues `get` and `list` requests against Core, `policy`, `metrics.k8s.io`, and Karpenter CRDs (`karpenter.sh`, `karpenter.k8s.aws`, `eks.amazonaws.com`, `karpenter.azure.com`).

Apply the minimal read-only `ClusterRole` from [`deploy/rbac-readonly.yaml`](deploy/rbac-readonly.yaml):

```bash
kubectl apply -f deploy/rbac-readonly.yaml
```

Then bind `ClusterRole/karplens-readonly` to your user, group, or `ServiceAccount` using the commented `ClusterRoleBinding` template in [`deploy/rbac-readonly.yaml`](deploy/rbac-readonly.yaml).

---

## Pricing Data

`karplens cost` and `karplens top` ship with an embedded multi-cloud (AWS & Azure) instance pricing catalog so they work completely offline (use `--offline` to disable background cache refresh). To inspect rates or refresh the local cache from public pricing feeds:

```bash
karplens pricing
karplens pricing --instance m6i.xlarge
karplens pricing --update --provider aws --region us-east-1
```

---

## License

MIT — see [`LICENSE`](LICENSE).
