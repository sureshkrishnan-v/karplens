// Package k8s implements strictly read-only Kubernetes typed and dynamic
// client loaders that assemble deterministic ClusterSnapshots.
package k8s

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/sureshkrishnan-v/karplens/internal/model"
)

const (
	// DefaultQPS is the client-side QPS limit applied to Kubernetes REST configs
	// to avoid default 5 QPS throttling during multi-resource cluster snapshots.
	DefaultQPS float32 = 20
	// DefaultBurst is the client-side burst limit paired with DefaultQPS.
	DefaultBurst = 40
	// metricsTimeout bounds best-effort metrics.k8s.io List calls so a slow or
	// unreachable metrics-server cannot delay or fail a cluster snapshot.
	metricsTimeout = 10 * time.Second
)

// ErrNilClient is returned when LoadSnapshot is called with a nil kubernetes.Interface.
var ErrNilClient = errors.New("kubernetes client is nil")

var (
	// NodePoolGVR is the Karpenter v1 NodePool GroupVersionResource.
	NodePoolGVR = schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodepools",
	}
	// NodeClaimGVR is the Karpenter v1 NodeClaim GroupVersionResource.
	NodeClaimGVR = schema.GroupVersionResource{
		Group:    "karpenter.sh",
		Version:  "v1",
		Resource: "nodeclaims",
	}
	// EC2NodeClassGVR is the Karpenter AWS provider v1 EC2NodeClass GroupVersionResource.
	EC2NodeClassGVR = schema.GroupVersionResource{
		Group:    "karpenter.k8s.aws",
		Version:  "v1",
		Resource: "ec2nodeclasses",
	}
	// AKSNodeClassGVR is the Karpenter Azure provider v1beta1 AKSNodeClass GroupVersionResource.
	AKSNodeClassGVR = schema.GroupVersionResource{
		Group:    "karpenter.azure.com",
		Version:  "v1beta1",
		Resource: "aksnodeclasses",
	}
	// EKSNodeClassGVR is the Amazon EKS Auto Mode v1 NodeClass GroupVersionResource.
	EKSNodeClassGVR = schema.GroupVersionResource{
		Group:    "eks.amazonaws.com",
		Version:  "v1",
		Resource: "nodeclasses",
	}
	// NodeMetricsGVR is the Kubernetes metrics.k8s.io/v1beta1 NodeMetrics GroupVersionResource.
	NodeMetricsGVR = schema.GroupVersionResource{
		Group:    "metrics.k8s.io",
		Version:  "v1beta1",
		Resource: "nodes",
	}
	// PodMetricsGVR is the Kubernetes metrics.k8s.io/v1beta1 PodMetrics GroupVersionResource.
	PodMetricsGVR = schema.GroupVersionResource{
		Group:    "metrics.k8s.io",
		Version:  "v1beta1",
		Resource: "pods",
	}
)

// TuneRestConfig applies explicit client-side QPS and Burst defaults to cfg
// when unset, preventing default 5 QPS / 10 Burst throttling during snapshots.
func TuneRestConfig(cfg *rest.Config) {
	if cfg == nil {
		return
	}
	if cfg.QPS <= 0 {
		cfg.QPS = DefaultQPS
	}
	if cfg.Burst <= 0 {
		cfg.Burst = DefaultBurst
	}
}

// LoadFromKubeconfig builds read-only Kubernetes typed and dynamic clients from
// kubeconfig/context and fetches a ClusterSnapshot.
func LoadFromKubeconfig(ctx context.Context, kubeconfig, contextName string) (*model.ClusterSnapshot, error) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		loadingRules.ExplicitPath = kubeconfig
	}
	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}

	clientCfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
	restCfg, err := clientCfg.ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	TuneRestConfig(restCfg)

	rawCfg, err := clientCfg.RawConfig()
	resolvedContext := contextName
	if err == nil && resolvedContext == "" {
		resolvedContext = rawCfg.CurrentContext
	}

	kubeClient, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	dynClient, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}

	snap, err := LoadSnapshot(ctx, kubeClient, dynClient)
	if err != nil {
		return nil, err
	}
	snap.Context = resolvedContext
	return snap, nil
}

// LoadSnapshot performs strictly read-only List calls against core Kubernetes
// and Karpenter v1 APIs concurrently to assemble an immutable ClusterSnapshot.
func LoadSnapshot(ctx context.Context, kubeClient kubernetes.Interface, dynClient dynamic.Interface) (*model.ClusterSnapshot, error) {
	if kubeClient == nil {
		return nil, ErrNilClient
	}

	listOpts := metav1.ListOptions{}

	optionalNodeClasses := []struct {
		gvr  schema.GroupVersionResource
		kind string
	}{
		{gvr: EC2NodeClassGVR, kind: "EC2NodeClass"},
		{gvr: AKSNodeClassGVR, kind: "AKSNodeClass"},
		{gvr: EKSNodeClassGVR, kind: "NodeClass"},
	}

	var (
		nodeList  *corev1.NodeList
		nodeErr   error
		podList   *corev1.PodList
		podErr    error
		pdbList   *policyv1.PodDisruptionBudgetList
		pdbErr    error
		eventList *corev1.EventList
		eventErr  error

		npList         *unstructured.UnstructuredList
		npErr          error
		ncList         *unstructured.UnstructuredList
		ncErr          error
		nodeClassLists = make([]*unstructured.UnstructuredList, len(optionalNodeClasses))
		nodeClassErrs  = make([]error, len(optionalNodeClasses))
		nmList         *unstructured.UnstructuredList
		nmErr          error
		pmList         *unstructured.UnstructuredList
		pmErr          error
	)

	var wg sync.WaitGroup

	wg.Add(4)
	go func() {
		defer wg.Done()
		nodeList, nodeErr = kubeClient.CoreV1().Nodes().List(ctx, listOpts)
	}()
	go func() {
		defer wg.Done()
		podList, podErr = kubeClient.CoreV1().Pods(metav1.NamespaceAll).List(ctx, listOpts)
	}()
	go func() {
		defer wg.Done()
		pdbList, pdbErr = kubeClient.PolicyV1().PodDisruptionBudgets(metav1.NamespaceAll).List(ctx, listOpts)
	}()
	go func() {
		defer wg.Done()
		eventList, eventErr = kubeClient.CoreV1().Events(metav1.NamespaceAll).List(ctx, listOpts)
	}()

	if dynClient != nil {
		wg.Add(4 + len(optionalNodeClasses))
		go func() {
			defer wg.Done()
			npList, npErr = dynClient.Resource(NodePoolGVR).List(ctx, listOpts)
		}()
		go func() {
			defer wg.Done()
			ncList, ncErr = dynClient.Resource(NodeClaimGVR).List(ctx, listOpts)
		}()
		for i, entry := range optionalNodeClasses {
			i, entry := i, entry
			go func() {
				defer wg.Done()
				nodeClassLists[i], nodeClassErrs[i] = dynClient.Resource(entry.gvr).List(ctx, listOpts)
			}()
		}
		go func() {
			defer wg.Done()
			mCtx, cancel := context.WithTimeout(ctx, metricsTimeout)
			defer cancel()
			nmList, nmErr = dynClient.Resource(NodeMetricsGVR).List(mCtx, listOpts)
		}()
		go func() {
			defer wg.Done()
			mCtx, cancel := context.WithTimeout(ctx, metricsTimeout)
			defer cancel()
			pmList, pmErr = dynClient.Resource(PodMetricsGVR).List(mCtx, listOpts)
		}()
	}

	wg.Wait()

	if nodeErr != nil {
		return nil, fmt.Errorf("list nodes: %w", nodeErr)
	}
	if podErr != nil {
		return nil, fmt.Errorf("list pods: %w", podErr)
	}
	if pdbErr != nil {
		return nil, fmt.Errorf("list poddisruptionbudgets: %w", pdbErr)
	}
	if eventErr != nil {
		return nil, fmt.Errorf("list events: %w", eventErr)
	}

	snap := &model.ClusterSnapshot{
		CapturedAt: time.Now().UTC(),
		Nodes:      convertNodes(nodeList.Items),
		Pods:       convertPods(podList.Items),
		PDBs:       convertPDBs(pdbList.Items),
		Events:     convertEvents(eventList.Items),
	}

	if dynClient == nil {
		sortSnapshot(snap)
		return snap, nil
	}

	if npErr != nil {
		if !isOptionalCRDError(npErr) {
			return nil, fmt.Errorf("list karpenter nodepools: %w", npErr)
		}
	} else if npList != nil {
		snap.NodePools = convertNodePools(npList.Items)
	}

	if ncErr != nil {
		if !isOptionalCRDError(ncErr) {
			return nil, fmt.Errorf("list karpenter nodeclaims: %w", ncErr)
		}
	} else if ncList != nil {
		snap.NodeClaims = convertNodeClaims(ncList.Items)
	}

	// Best-effort provider NodeClass loading (AWS EKS, AKS NAP, etc.).
	for i, entry := range optionalNodeClasses {
		if nodeClassErrs[i] != nil {
			if !isOptionalCRDError(nodeClassErrs[i]) {
				return nil, fmt.Errorf("list %s: %w", entry.gvr.Resource, nodeClassErrs[i])
			}
			continue
		}
		if nodeClassLists[i] != nil {
			snap.NodeClasses = append(snap.NodeClasses, convertNodeClasses(nodeClassLists[i].Items, entry.gvr.Group, entry.kind)...)
		}
	}

	sortSnapshot(snap)

	// Best-effort read-only metrics.k8s.io/v1beta1 NodeMetrics and PodMetrics merging.
	// Any error (timeout, 503 ServiceUnavailable, 404, 403, unreachable metrics-server)
	// is non-fatal so metrics-server issues never fail LoadSnapshot.
	if nmErr == nil && nmList != nil {
		applyNodeMetrics(snap.Nodes, nmList.Items)
	}
	if pmErr == nil && pmList != nil {
		applyPodMetrics(snap.Pods, pmList.Items)
	}

	return snap, nil
}

func sortSnapshot(snap *model.ClusterSnapshot) {
	sort.Slice(snap.Nodes, func(i, j int) bool {
		return snap.Nodes[i].Name < snap.Nodes[j].Name
	})
	sort.Slice(snap.Pods, func(i, j int) bool {
		if snap.Pods[i].Namespace != snap.Pods[j].Namespace {
			return snap.Pods[i].Namespace < snap.Pods[j].Namespace
		}
		return snap.Pods[i].Name < snap.Pods[j].Name
	})
	sort.Slice(snap.PDBs, func(i, j int) bool {
		if snap.PDBs[i].Namespace != snap.PDBs[j].Namespace {
			return snap.PDBs[i].Namespace < snap.PDBs[j].Namespace
		}
		return snap.PDBs[i].Name < snap.PDBs[j].Name
	})
	sort.Slice(snap.Events, func(i, j int) bool {
		if !snap.Events[i].LastTimestamp.Equal(snap.Events[j].LastTimestamp) {
			return snap.Events[i].LastTimestamp.After(snap.Events[j].LastTimestamp)
		}
		if snap.Events[i].Namespace != snap.Events[j].Namespace {
			return snap.Events[i].Namespace < snap.Events[j].Namespace
		}
		if snap.Events[i].InvolvedKind != snap.Events[j].InvolvedKind {
			return snap.Events[i].InvolvedKind < snap.Events[j].InvolvedKind
		}
		if snap.Events[i].InvolvedName != snap.Events[j].InvolvedName {
			return snap.Events[i].InvolvedName < snap.Events[j].InvolvedName
		}
		if snap.Events[i].Reason != snap.Events[j].Reason {
			return snap.Events[i].Reason < snap.Events[j].Reason
		}
		return snap.Events[i].Message < snap.Events[j].Message
	})
	sort.Slice(snap.NodePools, func(i, j int) bool {
		return snap.NodePools[i].Name < snap.NodePools[j].Name
	})
	sort.Slice(snap.NodeClaims, func(i, j int) bool {
		return snap.NodeClaims[i].Name < snap.NodeClaims[j].Name
	})
	sort.Slice(snap.NodeClasses, func(i, j int) bool {
		if snap.NodeClasses[i].Kind != snap.NodeClasses[j].Kind {
			return snap.NodeClasses[i].Kind < snap.NodeClasses[j].Kind
		}
		if snap.NodeClasses[i].Name != snap.NodeClasses[j].Name {
			return snap.NodeClasses[i].Name < snap.NodeClasses[j].Name
		}
		return snap.NodeClasses[i].Group < snap.NodeClasses[j].Group
	})
}

func isOptionalCRDError(err error) bool {
	return apierrors.IsNotFound(err) ||
		apierrors.IsForbidden(err) ||
		meta.IsNoMatchError(err)
}

func convertNodes(items []corev1.Node) []model.NodeInfo {
	out := make([]model.NodeInfo, 0, len(items))
	for i := range items {
		n := &items[i]
		info := model.NodeInfo{
			Name:              n.Name,
			Labels:            copyStringMap(n.Labels),
			Annotations:       copyStringMap(n.Annotations),
			Unschedulable:     n.Spec.Unschedulable,
			CreationTimestamp: n.CreationTimestamp.Time,
			Allocatable:       convertCoreResources(n.Status.Allocatable),
			Capacity:          convertCoreResources(n.Status.Capacity),
		}
		if n.DeletionTimestamp != nil {
			t := n.DeletionTimestamp.Time
			info.DeletionTimestamp = &t
		}
		if len(n.Spec.Taints) > 0 {
			info.Taints = make([]model.Taint, 0, len(n.Spec.Taints))
			for _, t := range n.Spec.Taints {
				info.Taints = append(info.Taints, model.Taint{
					Key:    t.Key,
					Value:  t.Value,
					Effect: string(t.Effect),
				})
			}
		}
		if len(n.Status.Conditions) > 0 {
			info.Conditions = make([]model.Condition, 0, len(n.Status.Conditions))
			for _, c := range n.Status.Conditions {
				mc := model.Condition{
					Type:               string(c.Type),
					Status:             string(c.Status),
					Reason:             c.Reason,
					Message:            c.Message,
					LastTransitionTime: c.LastTransitionTime.Time,
				}
				info.Conditions = append(info.Conditions, mc)
				if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
					info.Ready = true
				}
			}
		}
		out = append(out, info)
	}
	return out
}

func convertPods(items []corev1.Pod) []model.PodInfo {
	out := make([]model.PodInfo, 0, len(items))
	for i := range items {
		p := &items[i]
		info := model.PodInfo{
			Name:              p.Name,
			Namespace:         p.Namespace,
			NodeName:          p.Spec.NodeName,
			Phase:             string(p.Status.Phase),
			Labels:            copyStringMap(p.Labels),
			Annotations:       copyStringMap(p.Annotations),
			NodeSelector:      copyStringMap(p.Spec.NodeSelector),
			Requests:          effectivePodRequests(p),
			Limits:            effectivePodLimits(p),
			CreationTimestamp: p.CreationTimestamp.Time,
		}
		for _, ow := range p.OwnerReferences {
			if ow.Controller != nil && *ow.Controller {
				info.OwnerKind = ow.Kind
				info.OwnerName = ow.Name
				break
			}
		}
		if info.OwnerKind == "" && len(p.OwnerReferences) > 0 {
			info.OwnerKind = p.OwnerReferences[0].Kind
			info.OwnerName = p.OwnerReferences[0].Name
		}
		for _, v := range p.Spec.Volumes {
			if v.EmptyDir != nil {
				info.HasEmptyDir = true
			}
			if v.HostPath != nil {
				info.HasHostPath = true
			}
		}
		if len(p.Spec.Tolerations) > 0 {
			info.Tolerations = make([]model.Toleration, 0, len(p.Spec.Tolerations))
			for _, tol := range p.Spec.Tolerations {
				info.Tolerations = append(info.Tolerations, model.Toleration{
					Key:      tol.Key,
					Operator: string(tol.Operator),
					Value:    tol.Value,
					Effect:   string(tol.Effect),
				})
			}
		}
		if len(p.Status.Conditions) > 0 {
			info.Conditions = make([]model.Condition, 0, len(p.Status.Conditions))
			for _, c := range p.Status.Conditions {
				info.Conditions = append(info.Conditions, model.Condition{
					Type:               string(c.Type),
					Status:             string(c.Status),
					Reason:             c.Reason,
					Message:            c.Message,
					LastTransitionTime: c.LastTransitionTime.Time,
				})
			}
		}
		out = append(out, info)
	}
	return out
}

func effectivePodRequests(p *corev1.Pod) model.ResourceList {
	return effectivePodResources(p, func(rr corev1.ResourceRequirements) corev1.ResourceList {
		return rr.Requests
	})
}

func effectivePodLimits(p *corev1.Pod) model.ResourceList {
	return effectivePodResources(p, func(rr corev1.ResourceRequirements) corev1.ResourceList {
		return rr.Limits
	})
}

func effectivePodResources(p *corev1.Pod, pick func(corev1.ResourceRequirements) corev1.ResourceList) model.ResourceList {
	var totalCPU, totalMem int64
	extra := map[string]int64{}

	for _, c := range p.Spec.Containers {
		rl := pick(c.Resources)
		if q, ok := rl[corev1.ResourceCPU]; ok {
			totalCPU += q.MilliValue()
		}
		if q, ok := rl[corev1.ResourceMemory]; ok {
			totalMem += q.Value()
		}
		for k, q := range rl {
			if k == corev1.ResourceCPU || k == corev1.ResourceMemory {
				continue
			}
			extra[string(k)] += q.Value()
		}
	}

	for _, c := range p.Spec.InitContainers {
		rl := pick(c.Resources)
		if q, ok := rl[corev1.ResourceCPU]; ok && q.MilliValue() > totalCPU {
			totalCPU = q.MilliValue()
		}
		if q, ok := rl[corev1.ResourceMemory]; ok && q.Value() > totalMem {
			totalMem = q.Value()
		}
		for k, q := range rl {
			if k == corev1.ResourceCPU || k == corev1.ResourceMemory {
				continue
			}
			if v := q.Value(); v > extra[string(k)] {
				extra[string(k)] = v
			}
		}
	}

	res := model.ResourceList{
		CPUMillis:   totalCPU,
		MemoryBytes: totalMem,
	}
	if len(extra) > 0 {
		res.Extra = extra
	}
	return res
}

func applyNodeMetrics(nodes []model.NodeInfo, items []unstructured.Unstructured) {
	if len(nodes) == 0 || len(items) == 0 {
		return
	}
	byName := make(map[string]int, len(nodes))
	for i := range nodes {
		byName[nodes[i].Name] = i
	}
	for i := range items {
		idx, ok := byName[items[i].GetName()]
		if !ok {
			continue
		}
		usageMap, found := nestedMap(items[i].Object, "usage")
		if !found {
			continue
		}
		nodes[idx].Usage = parseResourceMap(usageMap)
		nodes[idx].HasUsage = true
	}
}

func applyPodMetrics(pods []model.PodInfo, items []unstructured.Unstructured) {
	if len(pods) == 0 || len(items) == 0 {
		return
	}
	byKey := make(map[string]int, len(pods))
	for i := range pods {
		byKey[pods[i].Namespace+"/"+pods[i].Name] = i
	}
	for i := range items {
		key := items[i].GetNamespace() + "/" + items[i].GetName()
		idx, ok := byKey[key]
		if !ok {
			continue
		}
		containers, found := nestedSlice(items[i].Object, "containers")
		if !found {
			continue
		}
		var totalCPU, totalMem int64
		extra := map[string]int64{}
		parsedAny := false
		for _, raw := range containers {
			cm, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			usageMap, hasUsage := nestedMap(cm, "usage")
			if !hasUsage {
				continue
			}
			parsed := parseResourceMap(usageMap)
			totalCPU += parsed.CPUMillis
			totalMem += parsed.MemoryBytes
			for k, v := range parsed.Extra {
				extra[k] += v
			}
			parsedAny = true
		}
		if !parsedAny {
			continue
		}
		usage := model.ResourceList{
			CPUMillis:   totalCPU,
			MemoryBytes: totalMem,
		}
		if len(extra) > 0 {
			usage.Extra = extra
		}
		pods[idx].Usage = usage
		pods[idx].HasUsage = true
	}
}

func convertPDBs(items []policyv1.PodDisruptionBudget) []model.PDBInfo {
	out := make([]model.PDBInfo, 0, len(items))
	for i := range items {
		pdb := &items[i]
		info := model.PDBInfo{
			Name:               pdb.Name,
			Namespace:          pdb.Namespace,
			CurrentHealthy:     pdb.Status.CurrentHealthy,
			DesiredHealthy:     pdb.Status.DesiredHealthy,
			DisruptionsAllowed: pdb.Status.DisruptionsAllowed,
		}
		if pdb.Spec.Selector != nil {
			info.MatchLabels = copyStringMap(pdb.Spec.Selector.MatchLabels)
		}
		out = append(out, info)
	}
	return out
}

func convertEvents(items []corev1.Event) []model.EventInfo {
	out := make([]model.EventInfo, 0, len(items))
	for i := range items {
		ev := &items[i]
		ts := ev.LastTimestamp.Time
		if ts.IsZero() && !ev.EventTime.IsZero() {
			ts = ev.EventTime.Time
		}
		if ts.IsZero() {
			ts = ev.CreationTimestamp.Time
		}
		out = append(out, model.EventInfo{
			Namespace:     ev.Namespace,
			InvolvedKind:  ev.InvolvedObject.Kind,
			InvolvedName:  ev.InvolvedObject.Name,
			Reason:        ev.Reason,
			Message:       ev.Message,
			Type:          ev.Type,
			LastTimestamp: ts,
			Count:         ev.Count,
		})
	}
	return out
}

func convertNodePools(items []unstructured.Unstructured) []model.NodePoolInfo {
	out := make([]model.NodePoolInfo, 0, len(items))
	for i := range items {
		obj := items[i].Object
		np := model.NodePoolInfo{
			Name:        items[i].GetName(),
			Labels:      copyStringMap(items[i].GetLabels()),
			Annotations: copyStringMap(items[i].GetAnnotations()),
		}

		if w, ok := nestedInt64(obj, "spec", "weight"); ok {
			np.Weight = &w
		}

		if tplLabels, ok := nestedStringMap(obj, "spec", "template", "metadata", "labels"); ok {
			np.TemplateLabels = copyStringMap(tplLabels)
		}

		if ncGroup, ok := nestedString(obj, "spec", "template", "spec", "nodeClassRef", "group"); ok {
			np.NodeClassRef.Group = ncGroup
		}
		if ncKind, ok := nestedString(obj, "spec", "template", "spec", "nodeClassRef", "kind"); ok {
			np.NodeClassRef.Kind = ncKind
		}
		if ncName, ok := nestedString(obj, "spec", "template", "spec", "nodeClassRef", "name"); ok {
			np.NodeClassRef.Name = ncName
		}

		if reqs, ok := nestedSlice(obj, "spec", "template", "spec", "requirements"); ok && len(reqs) > 0 {
			np.Requirements = make([]model.Requirement, 0, len(reqs))
			for _, raw := range reqs {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				key, _ := nestedString(m, "key")
				op, _ := nestedString(m, "operator")
				vals, _ := nestedStringSlice(m, "values")
				np.Requirements = append(np.Requirements, model.Requirement{
					Key:      key,
					Operator: op,
					Values:   vals,
				})
			}
		}

		if taints, ok := nestedSlice(obj, "spec", "template", "spec", "taints"); ok && len(taints) > 0 {
			np.Taints = make([]model.Taint, 0, len(taints))
			for _, raw := range taints {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				key, _ := nestedString(m, "key")
				val, _ := nestedString(m, "value")
				eff, _ := nestedString(m, "effect")
				np.Taints = append(np.Taints, model.Taint{
					Key:    key,
					Value:  val,
					Effect: eff,
				})
			}
		}

		if ea, ok := nestedString(obj, "spec", "template", "spec", "expireAfter"); ok && ea != "" {
			np.ExpireAfter = ea
		} else {
			np.ExpireAfter = "720h"
		}
		if tgp, ok := nestedString(obj, "spec", "template", "spec", "terminationGracePeriod"); ok {
			np.TerminationGracePeriod = tgp
		}

		if policy, ok := nestedString(obj, "spec", "disruption", "consolidationPolicy"); ok {
			np.ConsolidationPolicy = policy
		}
		if after, ok := nestedString(obj, "spec", "disruption", "consolidateAfter"); ok {
			np.ConsolidateAfter = after
		}
		if budgets, ok := nestedSlice(obj, "spec", "disruption", "budgets"); ok && len(budgets) > 0 {
			np.Budgets = make([]model.DisruptionBudget, 0, len(budgets))
			for _, raw := range budgets {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				nodes, _ := nestedString(m, "nodes")
				sched, _ := nestedString(m, "schedule")
				dur, _ := nestedString(m, "duration")
				reasons, _ := nestedStringSlice(m, "reasons")
				np.Budgets = append(np.Budgets, model.DisruptionBudget{
					Nodes:    nodes,
					Schedule: sched,
					Duration: dur,
					Reasons:  reasons,
				})
			}
		}

		if limits, ok := nestedMap(obj, "spec", "limits"); ok {
			np.Limits = parseResourceMap(limits)
		}
		if resources, ok := nestedMap(obj, "status", "resources"); ok {
			np.Resources = parseResourceMap(resources)
		}
		np.Conditions = parseConditions(obj)

		out = append(out, np)
	}
	return out
}

func convertNodeClaims(items []unstructured.Unstructured) []model.NodeClaimInfo {
	out := make([]model.NodeClaimInfo, 0, len(items))
	for i := range items {
		obj := items[i].Object
		labels := copyStringMap(items[i].GetLabels())
		nc := model.NodeClaimInfo{
			Name:              items[i].GetName(),
			NodePoolName:      labels["karpenter.sh/nodepool"],
			InstanceType:      labels["node.kubernetes.io/instance-type"],
			CapacityType:      labels["karpenter.sh/capacity-type"],
			Zone:              labels["topology.kubernetes.io/zone"],
			Labels:            labels,
			Annotations:       copyStringMap(items[i].GetAnnotations()),
			CreationTimestamp: items[i].GetCreationTimestamp().Time,
			Conditions:        parseConditions(obj),
		}
		if dt := items[i].GetDeletionTimestamp(); dt != nil {
			t := dt.Time
			nc.DeletionTimestamp = &t
			nc.Deleting = true
		}
		if nodeName, ok := nestedString(obj, "status", "nodeName"); ok {
			nc.NodeName = nodeName
		}
		if providerID, ok := nestedString(obj, "status", "providerID"); ok {
			nc.ProviderID = providerID
		}
		if imageID, ok := nestedString(obj, "status", "imageID"); ok {
			nc.ImageID = imageID
		}
		if alloc, ok := nestedMap(obj, "status", "allocatable"); ok {
			nc.Allocatable = parseResourceMap(alloc)
		}
		if capMap, ok := nestedMap(obj, "status", "capacity"); ok {
			nc.Capacity = parseResourceMap(capMap)
		}

		out = append(out, nc)
	}
	return out
}

func convertNodeClasses(items []unstructured.Unstructured, group, kind string) []model.NodeClassInfo {
	out := make([]model.NodeClassInfo, 0, len(items))
	for i := range items {
		obj := items[i].Object
		nc := model.NodeClassInfo{
			Name:        items[i].GetName(),
			Kind:        kind,
			Group:       group,
			Annotations: copyStringMap(items[i].GetAnnotations()),
			Conditions:  parseConditions(obj),
		}
		if amis, ok := nestedSlice(obj, "status", "amis"); ok && len(amis) > 0 {
			nc.AMIIDs = make([]string, 0, len(amis))
			for _, raw := range amis {
				m, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if id, ok2 := nestedString(m, "id"); ok2 && id != "" {
					nc.AMIIDs = append(nc.AMIIDs, id)
				}
			}
		}
		out = append(out, nc)
	}
	return out
}

func parseConditions(obj map[string]any) []model.Condition {
	rawConds, ok := nestedSlice(obj, "status", "conditions")
	if !ok {
		return nil
	}
	conds := make([]model.Condition, 0, len(rawConds))
	for _, raw := range rawConds {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		cType, _ := nestedString(m, "type")
		cStatus, _ := nestedString(m, "status")
		cReason, _ := nestedString(m, "reason")
		cMsg, _ := nestedString(m, "message")
		cTimeStr, _ := nestedString(m, "lastTransitionTime")
		var ts time.Time
		if cTimeStr != "" {
			if parsed, err := time.Parse(time.RFC3339, cTimeStr); err == nil {
				ts = parsed
			}
		}
		conds = append(conds, model.Condition{
			Type:               cType,
			Status:             cStatus,
			Reason:             cReason,
			Message:            cMsg,
			LastTransitionTime: ts,
		})
	}
	return conds
}

func nestedString(obj map[string]any, fields ...string) (string, bool) {
	v, found, err := unstructured.NestedString(obj, fields...)
	if err != nil || !found {
		return "", false
	}
	return v, true
}

func nestedInt64(obj map[string]any, fields ...string) (int64, bool) {
	v, found, err := unstructured.NestedInt64(obj, fields...)
	if err != nil || !found {
		return 0, false
	}
	return v, true
}

func nestedStringMap(obj map[string]any, fields ...string) (map[string]string, bool) {
	v, found, err := unstructured.NestedStringMap(obj, fields...)
	if err != nil || !found {
		return nil, false
	}
	return v, true
}

func nestedStringSlice(obj map[string]any, fields ...string) ([]string, bool) {
	v, found, err := unstructured.NestedStringSlice(obj, fields...)
	if err != nil || !found {
		return nil, false
	}
	return v, true
}

func nestedSlice(obj map[string]any, fields ...string) ([]any, bool) {
	v, found, err := unstructured.NestedSlice(obj, fields...)
	if err != nil || !found {
		return nil, false
	}
	return v, true
}

func nestedMap(obj map[string]any, fields ...string) (map[string]any, bool) {
	v, found, err := unstructured.NestedMap(obj, fields...)
	if err != nil || !found {
		return nil, false
	}
	return v, true
}

func parseResourceMap(m map[string]any) model.ResourceList {
	var res model.ResourceList
	extra := map[string]int64{}

	for k, v := range m {
		strVal := fmt.Sprint(v)
		q, err := resource.ParseQuantity(strVal)
		if err != nil {
			continue
		}
		switch k {
		case "cpu":
			res.CPUMillis = q.MilliValue()
		case "memory":
			res.MemoryBytes = q.Value()
		default:
			extra[k] = q.Value()
		}
	}
	if len(extra) > 0 {
		res.Extra = extra
	}
	return res
}

func convertCoreResources(rl corev1.ResourceList) model.ResourceList {
	var res model.ResourceList
	extra := map[string]int64{}
	for k, q := range rl {
		switch k {
		case corev1.ResourceCPU:
			res.CPUMillis = q.MilliValue()
		case corev1.ResourceMemory:
			res.MemoryBytes = q.Value()
		default:
			extra[string(k)] = q.Value()
		}
	}
	if len(extra) > 0 {
		res.Extra = extra
	}
	return res
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
