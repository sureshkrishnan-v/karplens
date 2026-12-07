# `karplens` — 2-Week Roadmap (`v0.1` $\rightarrow$ `v1.0`)

> **Goal:** Ship a production-grade, zero-bloat, single-binary Karpenter v1 diagnostic CLI & TUI in 14 days, validated entirely via unit tests, `fake.NewSimpleDynamicClient`, and `--demo` mode before touching any live cluster.

---

## 1. Milestone Overview

| Milestone | Target | Theme | Core Deliverables |
| :--- | :--- | :--- | :--- |
| **`v0.1`** | Days 1–4 | Core Engine + `why-not` + `--demo` | Snapshot fetcher (`client-go` typed + dynamic), synthetic `--demo` cluster, `why-not` blocker engine, `budget` cron evaluator, table/JSON/YAML output. |
| **`v0.4`** | Days 5–8 | Full Diagnostic Suite | `pending` matcher, `drift` classifier, `doctor` health auditor, comprehensive `fake.NewSimpleDynamicClient` test suite. |
| **`v0.7`** | Days 9–11 | Cost + Bubble Tea TUI | Embedded EC2 Spot/OD pricing catalog, `cost` waste analyzer (with optional `metrics-server`), `top` interactive Bubble Tea TUI with `why-not` drill-down. |
| **`v1.0`** | Days 12–14 | Packaging, Krew & Launch | GoReleaser static builds, Krew plugin manifest (`kubectl karpenter`), Homebrew tap, VHS terminal GIFs, Show HN & `r/kubernetes` launch. |

---

## 2. Detailed 14-Day Execution Plan

### Phase 1: `v0.1` — Foundation, `--demo`, & `why-not` (Days 1–4)
* **Day 1: Repo Scaffold & Snapshot Layer (`internal/k8s`)**
  * Initialize Go module, CLI (`cmd/karplens`), global flags (`--kubeconfig`, `--context`, `-o`, `--nodepool`, `--demo`).
  * Implement `internal/k8s/client.go` with typed `kubernetes.Interface` and `dynamic.Interface` GVRs for `karpenter.sh/v1` (`nodepools`, `nodeclaims`) and `karpenter.k8s.aws/v1` (`ec2nodeclasses`).
  * Implement parallel `errgroup` `FetchSnapshot(ctx)` and lean `Unstructured` decoders in `internal/k8s/parse.go`.
* **Day 2: Synthetic `--demo` Cluster (`internal/demo`)**
  * Build a deterministic 8-node synthetic EKS + Karpenter v1 `ClusterSnapshot` covering all major pain points:
    1. Underutilized node blocked by a `minAvailable: 1` PDB (`disruptionsAllowed: 0`).
    2. Underutilized node blocked by a pod with `karpenter.sh/do-not-disrupt: "true"`.
    3. Drifted node (stale AMI + `nodepool-hash` mismatch) stalled by an exhausted `Drifted` disruption budget.
    4. Active draining node (`karpenter.sh/disrupted:NoSchedule`) consuming the budget slot.
    5. Healthy Spot node & healthy On-Demand node.
    6. Stuck `NodeClaim` (`Launched=True`, `Registered=False`) triggering `NodeRegistrationHealthy=False`.
    7. Pending GPU/ARM pod with no matching `NodePool` + pending pod hitting `NodePool.spec.limits`.
    8. Misconfigured `EC2NodeClass` with `SubnetsReady=False`.
* **Day 3: `why-not` & Disruption Budget Engine (`internal/analyzer/whynot.go`, `budget.go`)**
  * Implement PDB selector matching (`labels.SelectorFromSet`), `do-not-disrupt` detection, `consolidateAfter` timer math, `Unconsolidatable`/`DisruptionBlocked` event correlation, and cron `schedule` + `duration` budget window evaluation.
* **Day 4: Output Renderers & `v0.1` Tag**
  * Implement Lipgloss table renderer + `-o json` / `-o yaml`.
  * Verify `karplens why-not --demo` and `karplens why-not --all --demo` end-to-end.

### Phase 2: `v0.4` — `pending`, `drift`, & `doctor` (Days 5–8)
* **Day 5: `pending` Subcommand (`internal/analyzer/pending.go`)**
  * Match pending pods against every `NodePool`'s `requirements`, `taints`/`tolerations`, `spec.limits` vs `status.resources`, and `NodeClassReady` status.
  * Surface human-readable rejection reasons per `NodePool` (e.g., `pool/general: taint dedicated=gpu:NoSchedule not tolerated; pool/gpu: cpu limit 64/64 exhausted`).
* **Day 6: `drift` Subcommand (`internal/analyzer/drift.go`)**
  * Compare `karpenter.sh/nodepool-hash`, `karpenter.k8s.aws/ec2nodeclass-hash`, and `NodeClaim.status.imageID` vs `EC2NodeClass.status.amis`.
  * Chain each drifted node into the blocker analyzer so operators immediately see *what* drifted and *why* it hasn't rotated yet.
* **Day 7: `doctor` Subcommand (`internal/analyzer/doctor.go`)**
  * Audit `EC2NodeClass` conditions (`SubnetsReady`, `SecurityGroupsReady`, `InstanceProfileReady`, `AMIsReady`, `ValidationSucceeded`), `NodePool` (`NodeRegistrationHealthy`, `NodeClassReady`), permanent `nodes: "0"` budget traps, and stuck `NodeClaim`s.
* **Day 8: Comprehensive Unit & Fake-Client Test Suite (`v0.4` Tag)**
  * Full test matrix using `k8s.io/client-go/dynamic/fake` + `k8s.io/client-go/kubernetes/fake` (see Section 3).

### Phase 3: `v0.7` — `cost` & Bubble Tea `top` TUI (Days 9–11)
* **Day 9: Embedded Pricing Catalog & `cost` Subcommand (`internal/pricing`, `internal/analyzer/cost.go`)**
  * Embed compact static AWS EC2 On-Demand + Spot reference rates (common EKS families: `m6i/m7i/m7g`, `c6i/c7i/c7g`, `r6i/r7i/r7g`, `t3`, `g5/g6`, `inf2`) with region multipliers and optional local JSON override.
  * Implement `--by nodepool|instance-type|capacity-type|zone`, request utilization vs optional `metrics-server` actual utilization, and top wasteful nodes with inline blocker reasons.
* **Day 10–11: Bubble Tea `top` TUI (`internal/tui`) (`v0.7` Tag)**
  * Build responsive Bubble Tea + Lipgloss TUI with header KPI strip, sortable node table, status badges (`Healthy`, `Drifted`, `Blocked`, `Draining`, `Unregistered`), `Enter` drill-down into `why-not` pane, `p`/`d` tabs for pending/drift, and `--demo` live simulation mode.

### Phase 4: `v1.0` — Packaging, Krew Manifest, & Launch (Days 12–14)
* **Day 12: Release Automation & RBAC Docs**
  * Configure `.goreleaser.yaml` (`CGO_ENABLED=0`, `linux`/`darwin` `amd64`/`arm64`, checksums, SBOM).
  * Finalize `deploy/clusterrole-readonly.yaml` and `plugins/karpenter.yaml` (Krew manifest).
  * Add GitHub Actions CI (`go test -race ./...`, `golangci-lint`, `govulncheck`, `--demo` smoke test matrix).
* **Day 13: Demo Assets & README Polish**
  * Record crisp 15-second terminal GIFs via Charm `vhs` showing `karplens top --demo`, `karplens why-not --demo`, and `karplens doctor --demo`.
  * Write concise README with 1-line install (`kubectl krew install karpenter` / `brew install`) and instant zero-cluster try-it command.
* **Day 14: `v1.0.0` Release & Community Launch**
  * Cut `v1.0.0` tag, submit Krew index PR (`kubernetes-sigs/krew-index`), and publish Show HN + `r/kubernetes` launch posts.

---

## 3. Testing Strategy (Zero Real Cluster Required)

1. **Fake Kubernetes & Dynamic Client Integration Tests (`internal/k8s`):**
   * Use `k8s.io/client-go/kubernetes/fake` (`fake.NewSimpleClientset`) for `Node`, `Pod`, `PodDisruptionBudget`, and `Event`.
   * Use `k8s.io/client-go/dynamic/fake` (`fake.NewSimpleDynamicClientWithCustomListKinds`) registered with `karpenter.sh/v1` (`NodePoolList`, `NodeClaimList`) and `karpenter.k8s.aws/v1` (`EC2NodeClassList`) to test `FetchSnapshot()` end-to-end, including graceful fallback when `metrics.k8s.io` or `karpenter.k8s.aws/v1` is missing.
2. **Table-Driven Pure Analyzer Tests (`internal/analyzer`):**
   * Edge cases for `why-not`: PDB `minAvailable` vs `maxUnavailable` percentage/int, `disruptionsAllowed: 0`, multiple PDBs matching one pod, `consolidateAfter` boundary timestamps, overlapping cron budget windows across midnight UTC, `WhenEmpty` vs `WhenEmptyOrUnderutilized`.
   * Edge cases for `pending`: multi-taint tolerations, `In`/`NotIn`/`Exists` requirement operators, `spec.limits` CPU/memory arithmetic.
   * Edge cases for `drift`: hash mismatch vs AMI mismatch vs `Drifted=True` with active drain.
3. **Golden Output & `--demo` Smoke Tests:**
   * Run every subcommand against `--demo` in `-o table` and `-o json` modes; validate JSON schemas and run `go test -race ./...` in CI.

---

## 4. Krew Plugin Manifest (`plugins/karplens.yaml`)

Distributing `karplens` via Krew enables seamless installation (`kubectl krew install karplens` $\rightarrow$ `kubectl karplens why <node>`):

```yaml
apiVersion: krew.googlecontainertools.github.com/v1alpha2
kind: Plugin
metadata:
  name: karplens
spec:
  version: "v1.0.0"
  homepage: https://github.com/sureshkrishnan-v/karplens
  shortDescription: "Diagnose Karpenter v1 consolidation, drift, pending pods, and cost"
  description: |
    karplens is a read-only diagnostic CLI and TUI for
    Karpenter v1 clusters. It answers why nodes aren't consolidating (PDBs,
    do-not-disrupt, disruption budgets), why pods are pending, what drifted,
    and where compute spend is wasted. Includes a zero-cluster --demo mode.
  platforms:
    - selector:
        matchLabels:
          os: linux
          arch: amd64
      uri: https://github.com/sureshkrishnan-v/karplens/releases/download/v1.0.0/karplens_1.0.0_linux_amd64.tar.gz
      sha256: "<sha256>"
      bin: karplens
    - selector:
        matchLabels:
          os: darwin
          arch: arm64
      uri: https://github.com/sureshkrishnan-v/karplens/releases/download/v1.0.0/karplens_1.0.0_darwin_arm64.tar.gz
      sha256: "<sha256>"
      bin: karplens
```

---

## 5. Show HN & `r/kubernetes` Launch Plan

### Positioning Hook
> **Title:** *Show HN: Karplens – A read-only CLI/TUI that explains why Karpenter v1 won't consolidate your nodes*

### Why It Resonates
* **Immediate zero-cluster gratification:** Readers can run `karplens top --demo` or `karplens why-not ip-10-0-1-42 --demo` on their laptop in 5 seconds without an AWS account or EKS cluster.
* **High-trust security posture:** Explicitly read-only, single static Go binary, zero in-cluster installation, least-privilege `ClusterRole` included in the repo.
* **Directly solves a universal EKS/Karpenter annoyance:** Every platform engineer who runs Karpenter has lost an hour chasing a PDB or disruption budget blocking consolidation.

### Launch Checklist
1. Lead the README and Show HN comment with a 15-second `vhs` GIF of `karplens why-not` + `karplens top --demo`.
2. Post a crisp technical walkthrough on `r/kubernetes` explaining the 7-object correlation graph (linking `Node` $\leftrightarrow$ `NodeClaim` $\leftrightarrow$ `NodePool` $\leftrightarrow$ `EC2NodeClass` $\leftrightarrow$ `Pod` $\leftrightarrow$ `PDB` $\leftrightarrow$ `Event`) rather than a bare promotional link.
3. Cross-post a short demo clip to the `#karpenter` channel in Kubernetes Slack inviting feedback on additional Karpenter v1 edge cases (e.g., Azure AKS NAP / generic `NodeClass` support in `v1.1`).
