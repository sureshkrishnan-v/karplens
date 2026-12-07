# Karpenter Operator Pain Points & Market Research (`karplens`)

> **Project:** `karplens` (installable as a `kubectl` plugin via Krew)  
> **Target APIs:** Karpenter v1 (`karpenter.sh/v1`, `karpenter.k8s.aws/v1`)  
> **Scope:** Read-only, client-side diagnostics CLI & TUI for Karpenter operators.

---

## 1. Executive Summary

Karpenter v1 (`karpenter.sh/v1`) replaced Cluster Autoscaler as the de facto node provisioning engine on EKS by moving bin-packing, consolidation, and drift remediation into an out-of-tree controller driven by internal scheduling simulations. That architecture delivers major cost and latency wins—but creates a severe **observability gap** during day-2 operations.

When a node refuses to consolidate, a pending pod hangs, or an AMI drift rollout stalls, the answer is never in one place. Operators must manually cross-reference **7 distinct Kubernetes resources** (`Node`, `NodeClaim`, `NodePool`, `EC2NodeClass`, `Pod`, `PodDisruptionBudget`, and `Event`) plus verbose controller logs (`-v 1`).

`karplens` eliminates that multi-object archaeology by fetching a read-only point-in-time snapshot from the Kubernetes API and answering concrete operational questions—*Why isn't this node consolidating? Why is this pod pending? What drifted and why is it stuck? Where is compute spend leaking?*—in a single terminal command.

---

## 2. Verified Top 8 Karpenter v1 Operator Pain Points

Each pain point below is grounded in Karpenter v1 CRD semantics (`karpenter.sh/v1`, `karpenter.k8s.aws/v1`), `kubernetes-sigs/karpenter` issue discussions, and recurring `r/kubernetes` operational threads.

### Pain Point 1: "Why isn't this underutilized node consolidating?"
* **Operator Symptom:** A node sits at 8% CPU / 12% memory for hours under `consolidationPolicy: WhenEmptyOrUnderutilized`, yet Karpenter never terminates or replaces it.
* **Real CRD / Controller Causes:**
  * A single pod on the node is protected by a restrictive `PodDisruptionBudget` (`status.disruptionsAllowed == 0`, e.g., `minAvailable: 1` on a 1-replica deployment). Karpenter requires a full drain and aborts the entire node consolidation if even 1 of 50 pods is PDB-blocked.
  * A pod or the node itself carries `karpenter.sh/do-not-disrupt: "true"` (or legacy `karpenter.sh/do-not-consolidate`).
  * `spec.disruption.consolidateAfter` timer has not elapsed—or frequent pod churn resets the evaluation window.
  * Scheduling simulation fails: pods have `hostPort`, local `emptyDir`/PVC constraints, strict `podAntiAffinity`/`topologySpreadConstraints`, or lack a cheaper valid instance type in `NodePool.spec.template.spec.requirements`.
* **Where the evidence hides:** `NodeClaim` status condition `Consolidatable=False`, Kubernetes `Event`s with `reason=DisruptionBlocked` or `reason=Unconsolidatable`, pod annotations, and `PodDisruptionBudget` status objects across all namespaces.

### Pain Point 2: Disruption Budget Slot Starvation & Schedule Lockouts
* **Operator Symptom:** Consolidation and drift replacement suddenly freeze across an entire `NodePool` with zero obvious errors on individual nodes.
* **Real CRD / Controller Causes:**
  * Karpenter v1 `NodePool.spec.disruption.budgets` enforces concurrent disruption caps (e.g., `nodes: "10%"` or `nodes: "1"`) optionally scoped by `reasons: [Empty, Underutilized, Drifted, Expired]` and cron `schedule` + `duration` windows.
  * If **one** node is stuck draining (`FailedDraining` due to a finalizer, long `terminationGracePeriodSeconds`, or a PDB), it consumes the active disruption budget slot and silently blocks all other nodes in the pool.
  * Overlapping time-window budgets (`nodes: "0"` during business hours) silently suppress disruption for specific reasons while allowing others, confusing operators who don't evaluate cron windows in UTC.
* **Where the evidence hides:** `NodePool.spec.disruption.budgets` cron/duration math correlated with currently tainted (`karpenter.sh/disrupted:NoSchedule`) or deleting `NodeClaim`s and `DisruptionBlocked` events.

### Pain Point 3: Pending Pods Freezing Consolidation or Failing Silently to Provision
* **Operator Symptom:** Pods sit in `Pending` with no `NodeClaim` created—or worse, a single unschedulable pending pod silently halts consolidation on completely unrelated healthy nodes.
* **Real CRD / Controller Causes:**
  * Karpenter includes pending pods in its disruption scheduling simulation to avoid removing capacity a pending pod might use; a stuck pending pod can therefore stall consolidation cluster-wide.
  * No `NodePool` satisfies the pod's `nodeSelector`, `nodeAffinity`, `tolerations`, architecture (`kubernetes.io/arch`), or capacity type requirements.
  * The matching `NodePool` has hit `spec.limits` (CPU/memory/GPU ceiling compared against `status.resources`).
  * Cloud capacity/quota exhaustion (`InsufficientInstanceCapacity`, vCPU limits) causes `NodeClaim` condition `Launched=False`.
* **Where the evidence hides:** Pod `Conditions` (`PodScheduled=False`), `FailedScheduling` events, `NodePool.spec.limits` vs `NodePool.status.resources`, `NodePool.spec.template.spec.taints`, and `NodeClaim` `Launched` condition messages.

### Pain Point 4: Silent Drift Backlog & Mystery Hash Mismatches
* **Operator Symptom:** After updating an EKS AMI alias (`al2023@latest`), security group, or `NodePool` label/taint, some nodes rotate and others stay `Drifted=True` indefinitely—and operators cannot tell *what* drifted or *why* replacement isn't progressing.
* **Real CRD / Controller Causes:**
  * Karpenter tracks static drift via `karpenter.sh/nodepool-hash` (+ `-hash-version`) and `karpenter.k8s.aws/ec2nodeclass-hash` (+ `-hash-version`) annotations copied from parent CRDs onto `NodeClaim`s, plus dynamic drift (resolved AMIs, subnets, security groups).
  * Hash annotations are opaque integers/strings: seeing `Drifted=True` tells you *that* a node drifted, not whether it's an AMI mismatch, a `NodePool` template change, or an `EC2NodeClass` update—nor whether a `Drifted`-reason disruption budget or PDB is blocking rotation.
* **Where the evidence hides:** Comparing `NodeClaim` annotations & `status.imageID` against `NodePool` annotations & `EC2NodeClass.status.amis`, plus `NodeClaim` `Drifted` condition and `DisruptionBlocked` events.

### Pain Point 5: The "Green NodePool" & Silent Node Registration Boot-Loop
* **Operator Symptom:** `kubectl get nodepools` reports `Ready=True`, yet workloads stay pending while EC2 instances launch, fail to join the cluster, time out, and terminate in a costly loop.
* **Real CRD / Controller Causes:**
  * `NodeClaim` reaches `Launched=True`, then hangs at `Registered=False` (`NodeNotFound`) because kubelet fails to bootstrap (bad userData, missing `aws-auth` / EKS Access Entry, broken VPC endpoint/NAT route, or SG blocking port 443 to the API server).
  * Karpenter reaps the unregistered `NodeClaim` after the registration timeout, leaving `NodePool` superficially healthy unless the operator specifically checks the `NodeRegistrationHealthy` condition.
* **Where the evidence hides:** `NodePool` condition `NodeRegistrationHealthy`, short-lived `NodeClaim` conditions (`Launched=True`, `Registered=False`, `Initialized=False`), and recent controller events.

### Pain Point 6: Broken `EC2NodeClass` AWS Resource Selectors
* **Operator Symptom:** Provisioning halts after a Terraform tag change or IAM policy update, with pods stuck pending and no new instances created.
* **Real CRD / Controller Causes:**
  * `EC2NodeClass` requires all discovery conditions to succeed before `Ready=True`: `SubnetsReady`, `SecurityGroupsReady`, `InstanceProfileReady`, `AMIsReady`, and `ValidationSucceeded`.
  * A typo in `subnetSelectorTerms` / `securityGroupSelectorTerms`, an invalid `amiSelectorTerms` alias, or an `AccessDenied` IAM error flips one sub-condition to `False`, cascading to `NodePool` condition `NodeClassReady=False`.
* **Where the evidence hides:** `EC2NodeClass.status.conditions` and `NodePool.status.conditions[type=NodeClassReady]`.

### Pain Point 7: Requests-vs-Reality Cost Blind Spot & Batch/CronJob Thrashing
* **Operator Symptom:** Teams assume Karpenter is saving maximum money because `eks-node-viewer` shows full bars—or conversely, short-lived batch jobs get repeatedly evicted mid-run under `WhenEmptyOrUnderutilized`.
* **Real CRD / Controller Causes:**
  * Viewing only pod *requests* hides severe idle waste (e.g., 4 vCPU requested, 0.2 vCPU used) and hides Spot vs On-Demand ratio imbalances or oversized minimum instance types.
  * Batch/CronJobs with small requests running on large instances trigger `Underutilized` consolidation unless isolated to a dedicated `NodePool` or annotated with `karpenter.sh/do-not-disrupt: "true"`.
* **Where the evidence hides:** `NodeClaim` labels (`node.kubernetes.io/instance-type`, `karpenter.sh/capacity-type`, `topology.kubernetes.io/zone`), `Node` allocatable vs Pod requests, and optional `metrics.k8s.io/v1beta1` (`NodeMetrics`) when metrics-server is present.

### Pain Point 8: Fragmented Multi-Object Incident Archaeology
* **Operator Symptom:** During an incident or cost review, an SRE runs 8+ `kubectl` + `jq` one-liners across `nodes`, `nodeclaims`, `nodepools`, `ec2nodeclasses`, `pods`, `pdb`, and `events` to assemble a mental model of one node's state.
* **Real CRD / Controller Causes:** Kubernetes normalizes state across CRDs, core objects, and ephemeral 1-hour `Event`s; Karpenter's controller logs are noisy JSON streams that require pod log RBAC (`pods/log`) many read-only operators lack.
* **Where the evidence hides:** Distributed across the API server—solvable cleanly by a client-side correlator that joins all 7 resource types in memory in <1 second.

---

## 3. Competitor & Ecosystem Gap Matrix

| Tool | Primary Strength | Consolidation `why-not` Diagnostics | Disruption Budget & Schedule Eval | Pending Pod vs `NodePool` Matching | Drift Root-Cause Breakdown | `EC2NodeClass` Health Checks | Zero In-Cluster Install | Offline `--demo` Mode |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **`awslabs/eks-node-viewer`** | Real-time terminal visualization of node packing & pod requests | ❌ None (blind to PDBs, `do-not-disrupt`, taints) | ❌ None | ❌ None | ❌ None (treats drifted nodes as normal) | ❌ None | ✅ Client binary | ❌ No |
| **`k9s`** | General-purpose K8s TUI for inspecting raw objects/CRDs | ❌ Raw YAML/describe only | ❌ Raw YAML only | ❌ Manual cross-ref | ❌ Raw hash strings only | ⚠️ Manual CRD view | ✅ Client binary | ❌ No |
| **`awslabs/lp4k`** *(LogParserForKarpenter)* | Regex-based CSV extraction from Karpenter JSON controller logs | ⚠️ Post-hoc log mining only (requires log access/exports) | ❌ No live budget state | ⚠️ Log lines only | ⚠️ Log lines only | ❌ None | ✅ Client binary | ❌ No |
| **Headlamp (Karpenter plugin)** | Web UI for browsing `NodePool`, `NodeClaim`, `EC2NodeClass` | ❌ No blocker correlation | ⚠️ Displays raw spec | ❌ None | ⚠️ Shows condition badge only | ⚠️ Displays raw status | ❌ Web UI / plugin setup | ❌ No |
| **OpenCost** | Cluster/namespace FinOps cost allocation & Prometheus metrics | ❌ None | ❌ None | ❌ None | ❌ None | ❌ None | ❌ In-cluster deployment + Prometheus | ❌ No |
| **`karplens`** | **Karpenter-native diagnostic CLI & TUI answering "why?"** | **✅ Full blocker graph (PDB, annotations, timers, events)** | **✅ Active slot count + cron window evaluation** | **✅ Matches pod constraints & limits against all `NodePool`s** | **✅ Hash + AMI diff + rotation blocker** | **✅ Full `doctor` condition audit** | **✅ Single static Go binary** | **✅ Built-in synthetic cluster** |

### Key Takeaways on `awslabs/eks-node-viewer` Blind Spots
`eks-node-viewer` is the closest terminal peer, and operators love it for live demos—but it is **a visualizer, not a debugger**:
1. **No disruption context:** It cannot tell you if a node is `Drifted`, `Unconsolidatable`, tainted `karpenter.sh/disrupted`, or blocked by a PDB or `karpenter.sh/do-not-disrupt`.
2. **Requests only:** It ignores `metrics-server` actual usage and does not inspect `NodePool` limits or disruption budgets.
3. **No pending-pod explanation:** When pods pile up in `Pending`, it cannot diagnose which `NodePool` constraint or `EC2NodeClass` failure prevented provisioning.

`karplens` is designed to be the tool you run **immediately after** `eks-node-viewer` shows something looks wrong—and `karplens top` brings disruption/drift badges directly into a Bubble Tea TUI.

---

## 4. Explicit Anti-Bloat Cut List (Non-Goals)

To keep `karplens` razor-sharp, auditable, and trivial for security-conscious platform teams to adopt on production clusters, the following are **explicitly out of scope**:

| Cut Item | Rationale |
| :--- | :--- |
| **Zero cluster mutations** (no `--fix`, no draining, no editing `NodePool`s, no removing `do-not-disrupt`) | Read-only guarantees safe execution in production with least-privilege RBAC. `karplens` prints exact diagnostic facts and copy-pasteable `kubectl` remediation hints—never mutates state. |
| **No Helm chart / in-cluster controller / CRD / DaemonSet** | Operators refuse to install yet another cluster agent just to debug their autoscaler. `karplens` is a single client-side Go binary using your existing `kubeconfig`. |
| **No mandatory AWS IAM credentials or live AWS SDK calls** | Everything needed for 95% of diagnostics lives in the Kubernetes API (`karpenter.sh/v1`, `karpenter.k8s.aws/v1`, core v1). Cost estimates use an embedded static EC2 price table (refreshable offline), avoiding IAM friction. |
| **No mandatory Prometheus / Grafana / Loki integration** | Must work out of the box on any vanilla EKS/Karpenter cluster. Optional `metrics-server` enrichment degrades gracefully when unavailable. |
| **No Karpenter `v1alpha5` / `v1beta1` legacy Provisioner support** | Targeting stable **Karpenter v1 (`karpenter.sh/v1`)** keeps the codebase clean, small, and aligned with current upstream support. |
| **No web UI / Electron app / browser server** | Terminal-first (`table`, `json`, `yaml`, and Bubble Tea TUI) fits SRE muscle memory and CI/scripting pipelines. |
| **No LLM/AI API dependency** | Deterministic, rule-based correlation against real K8s state is faster, offline-safe, testable, and 100% free of hallucinations. |
