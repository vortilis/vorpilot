// pod.go provides cell extractor for Kubernetes Pods.
//
// Columns match kubectl get pods output:
// - NAME, READY, STATUS, RESTARTS, AGE (default)
// - IP, NODE, NOMINATED NODE, READINESS GATES (wide)
//
// Scout-specific columns (from enriched objects):
// - CPU, MEM (wide) - current usage from _scout_metrics
// - CPU_REQ, CPU_LIM, MEM_REQ, MEM_LIM (priority 2) - resource requests/limits
//
// Custom resources (nvidia.com/gpu, etc.) are returned in CustomResources map.
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
	"vortilis.com/vorpilot/internal/core/printers"
)

// Standard resource names that go into cells, not CustomResources
var standardResources = map[string]bool{
	"cpu":               true,
	"memory":            true,
	"ephemeral-storage": true,
	"hugepages":         true, // prefix match handled separately
}

// PodExtractor extracts cells from core/v1 Pod objects.
type PodExtractor struct {
	columns []printers.ColumnDef
}

// NewPodExtractor creates a new PodExtractor.
func NewPodExtractor() *PodExtractor {
	return &PodExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the pod", 0),
		columnDef("READY", "string", "", "Number of ready containers / total containers", 0),
		columnDef("STATUS", "string", "", "Pod status (Running, Pending, etc.)", 0),
		columnDef("RESTARTS", "string", "", "Total container restarts with last restart time", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
		columnDef("IP", "string", "", "Pod IP address", 1),
		columnDef("NODE", "string", "", "Node name where pod is scheduled", 1),
		columnDef("NOMINATED NODE", "string", "", "Nominated node for preemption", 1),
		columnDef("READINESS GATES", "string", "", "Readiness gates status", 1),
		columnDef("CPU", "string", "", "Current CPU usage from metrics-server", 1),
		columnDef("MEM", "string", "", "Current memory usage from metrics-server", 1),
		columnDef("CPU_REQ", "string", "", "Sum of CPU requests", 2),
		columnDef("CPU_LIM", "string", "", "Sum of CPU limits", 2),
		columnDef("MEM_REQ", "string", "", "Sum of memory requests", 2),
		columnDef("MEM_LIM", "string", "", "Sum of memory limits", 2),
	}}
}

// Columns returns the column definitions for Pod.
func (p *PodExtractor) Columns() []printers.ColumnDef {
	return p.columns
}

// Extract extracts cell values from a Pod object.
func (p *PodExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(p.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// READY: readyContainers/totalContainers
	readyContainers, totalContainers := p.countContainerStatus(obj)
	cells[1] = fmt.Sprintf("%d/%d", readyContainers, totalContainers)

	// STATUS
	cells[2] = p.extractPodStatus(obj)

	// RESTARTS
	cells[3] = p.extractRestarts(obj)

	// AGE
	cells[4] = ExtractAge(obj)

	// IP
	cells[5] = ExtractString(obj, "status", "podIP")
	if cells[5] == "" {
		cells[5] = NoneValue
	}

	// NODE
	cells[6] = ExtractString(obj, "spec", "nodeName")
	if cells[6] == "" {
		cells[6] = NoneValue
	}

	// NOMINATED NODE
	cells[7] = ExtractString(obj, "status", "nominatedNodeName")
	if cells[7] == "" {
		cells[7] = NoneValue
	}

	// READINESS GATES
	cells[8] = p.extractReadinessGates(obj)

	// CPU (from Scout metrics enrichment)
	cells[9] = p.extractScoutMetric(obj, "cpu")

	// MEM (from Scout metrics enrichment)
	cells[10] = p.extractScoutMetric(obj, "memory")

	// Resource requests/limits
	cpuReq, cpuLim, memReq, memLim := p.extractResourceTotals(obj)
	cells[11] = cpuReq
	cells[12] = cpuLim
	cells[13] = memReq
	cells[14] = memLim

	// Extract custom resources (GPU, hugepages, etc.)
	customResources := p.extractCustomResources(obj)

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   customResources,
		StructuredData:    p.buildPodStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// buildPodStructuredData returns labels + timestamps + full status object + spec.nodeName + owner.
// Uses BuildStructuredData as base (labels + timestamps), then adds status, nodeName and owner.
// nodeName is omitted for unscheduled pods (empty value); owner is always there.
func (p *PodExtractor) buildPodStructuredData(obj map[string]any) map[string]any {
	result := BuildStructuredData(obj) // labels + timestamps

	if status, ok := obj["status"].(map[string]any); ok {
		if result == nil {
			result = map[string]any{}
		}
		result["status"] = status
	}

	// Add spec.nodeName for field selector support in frontend QuickInfoBar
	if spec, ok := obj["spec"].(map[string]any); ok {
		if nodeName, ok := spec["nodeName"].(string); ok && nodeName != "" {
			if result == nil {
				result = map[string]any{}
			}
			result["nodeName"] = nodeName
		}
	}

	if result == nil {
		result = map[string]any{}
	}
	result["owner"] = podOwner(obj)

	return result
}

// podOwner says who runs the pod, for the icon beside its name: kind
// and name of its controller, or of its first owner when none is marked as the
// controller; empty for a pod nobody owns. A ReplicaSet with the pod's
// pod-template-hash in its name is reported as its Deployment. custom marks a
// kind outside the built-in API groups: an operator's resource, whatever its
// name (a batch.volcano.sh Job is not a Job). informer.WorkloadOwner has the
// same ReplicaSet rule; it answers which workload a pod counts for, and a pod
// with no controller counts for none.
func podOwner(obj map[string]any) map[string]any {
	metadata, _ := obj["metadata"].(map[string]any)
	refs, _ := metadata["ownerReferences"].([]any)
	var owner map[string]any
	for _, item := range refs {
		ref, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if owner == nil {
			owner = ref
		}
		if controller, _ := ref["controller"].(bool); controller {
			owner = ref
			break
		}
	}
	if owner == nil {
		return map[string]any{}
	}
	kind, _ := owner["kind"].(string)
	name, _ := owner["name"].(string)
	apiVersion, _ := owner["apiVersion"].(string)
	result := map[string]any{"kind": kind, "name": name}
	if !builtinOwnerAPI(apiVersion) {
		result["custom"] = true
		return result
	}
	if kind == "ReplicaSet" {
		hash := ExtractString(obj, "metadata", "labels", "pod-template-hash")
		if deployment, found := strings.CutSuffix(name, "-"+hash); hash != "" && found && deployment != "" {
			result["kind"], result["name"] = "Deployment", deployment
		}
	}
	return result
}

// builtinOwnerAPI reports the API groups of the built-in pod owners. The group
// is what tells them from a custom resource of the same kind.
func builtinOwnerAPI(apiVersion string) bool {
	group, _, found := strings.Cut(apiVersion, "/")
	return !found || group == "apps" || group == "batch"
}

// countContainerStatus counts ready and total containers.
func (p *PodExtractor) countContainerStatus(obj map[string]any) (ready, total int) {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return 0, 0
	}

	containerStatuses, ok := status["containerStatuses"].([]any)
	if !ok {
		// Fall back to spec.containers count
		spec, ok := obj["spec"].(map[string]any)
		if ok {
			containers, ok := spec["containers"].([]any)
			if ok {
				return 0, len(containers)
			}
		}
		return 0, 0
	}

	total = len(containerStatuses)
	for _, cs := range containerStatuses {
		containerStatus, ok := cs.(map[string]any)
		if !ok {
			continue
		}
		isReady, _ := containerStatus["ready"].(bool)
		if isReady {
			ready++
		}
	}

	return ready, total
}

// extractPodStatus extracts the pod status string.
// This matches kubectl's logic for determining pod status.
func (p *PodExtractor) extractPodStatus(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	phase, _ := status["phase"].(string)
	reason := podScheduledReason(status, phase)
	if initReason, found := podInitContainerReason(status); found {
		return initReason
	}
	reason = podContainerReason(status, reason)
	if podIsTerminating(obj) {
		reason = "Terminating"
	}

	if reason == "" {
		return UnknownValue
	}
	return reason
}

func podScheduledReason(status map[string]any, fallback string) string {
	conditions, _ := status["conditions"].([]any)
	for _, value := range conditions {
		condition, _ := value.(map[string]any)
		conditionType, _ := condition["type"].(string)
		conditionStatus, _ := condition["status"].(string)
		conditionReason, _ := condition["reason"].(string)
		if conditionType == "PodScheduled" && conditionStatus == "False" && conditionReason != "" {
			fallback = conditionReason
		}
	}
	return fallback
}

func podInitContainerReason(status map[string]any) (string, bool) {
	containerStatuses, _ := status["initContainerStatuses"].([]any)
	for index, value := range containerStatuses {
		containerStatus, _ := value.(map[string]any)
		state, _ := containerStatus["state"].(map[string]any)
		if reason, found := initContainerStateReason(state, index, len(containerStatuses)); found {
			return reason, true
		}
	}
	return "", false
}

func initContainerStateReason(state map[string]any, index, total int) (string, bool) {
	if terminated, ok := state["terminated"].(map[string]any); ok {
		exitCode, _ := numberValue(terminated["exitCode"])
		if exitCode == 0 {
			return "", false
		}
		if reason, _ := terminated["reason"].(string); reason != "" {
			return "Init:" + reason, true
		}
		return fmt.Sprintf("Init:ExitCode:%d", exitCode), true
	}
	waiting, ok := state["waiting"].(map[string]any)
	if !ok {
		return "", false
	}
	if reason, _ := waiting["reason"].(string); reason != "" {
		return "Init:" + reason, true
	}
	return fmt.Sprintf("Init:%d/%d", index, total), true
}

func podContainerReason(status map[string]any, fallback string) string {
	containerStatuses, _ := status["containerStatuses"].([]any)
	for _, value := range containerStatuses {
		containerStatus, _ := value.(map[string]any)
		state, _ := containerStatus["state"].(map[string]any)
		fallback = containerStateReason(state, fallback)
	}
	return fallback
}

func containerStateReason(state map[string]any, fallback string) string {
	if waiting, ok := state["waiting"].(map[string]any); ok {
		if reason, _ := waiting["reason"].(string); reason != "" {
			return reason
		}
		return fallback
	}
	terminated, ok := state["terminated"].(map[string]any)
	if !ok {
		return fallback
	}
	if reason, _ := terminated["reason"].(string); reason != "" {
		return reason
	}
	if signal, ok := numberValue(terminated["signal"]); ok && signal != 0 {
		return fmt.Sprintf("Signal:%d", signal)
	}
	if exitCode, ok := numberValue(terminated["exitCode"]); ok {
		return fmt.Sprintf("ExitCode:%d", exitCode)
	}
	return fallback
}

func podIsTerminating(obj map[string]any) bool {
	metadata, _ := obj["metadata"].(map[string]any)
	deletionTimestamp, _ := metadata["deletionTimestamp"].(string)
	return deletionTimestamp != ""
}

// extractRestarts extracts total restarts and last restart time.
func (p *PodExtractor) extractRestarts(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return "0"
	}

	containerStatuses, ok := status["containerStatuses"].([]any)
	if !ok {
		return "0"
	}

	var totalRestarts int64
	var lastRestartTime time.Time

	for _, cs := range containerStatuses {
		containerStatus, ok := cs.(map[string]any)
		if !ok {
			continue
		}
		totalRestarts += podRestartCount(containerStatus["restartCount"])
		if restartedAt := podLastRestartTime(containerStatus); restartedAt.After(lastRestartTime) {
			lastRestartTime = restartedAt
		}
	}

	if totalRestarts == 0 {
		return "0"
	}

	if lastRestartTime.IsZero() {
		return fmt.Sprintf("%d", totalRestarts)
	}

	// Format like kubectl: "5 (2h ago)"
	age := duration.HumanDuration(time.Since(lastRestartTime))
	return fmt.Sprintf("%d (%s ago)", totalRestarts, age)
}

func podRestartCount(value any) int64 {
	count, _ := numberValue(value)
	return count
}

func podLastRestartTime(containerStatus map[string]any) time.Time {
	lastState, _ := containerStatus["lastState"].(map[string]any)
	terminated, _ := lastState["terminated"].(map[string]any)
	finishedAt, _ := terminated["finishedAt"].(string)
	restartedAt, _ := time.Parse(time.RFC3339, finishedAt)
	return restartedAt
}

// extractReadinessGates extracts readiness gates status.
func (p *PodExtractor) extractReadinessGates(obj map[string]any) string {
	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return NoneValue
	}

	readinessGates, ok := spec["readinessGates"].([]any)
	if !ok || len(readinessGates) == 0 {
		return NoneValue
	}

	status, ok := obj["status"].(map[string]any)
	if !ok {
		return fmt.Sprintf("0/%d", len(readinessGates))
	}

	conditions, ok := status["conditions"].([]any)
	if !ok {
		return fmt.Sprintf("0/%d", len(readinessGates))
	}

	// Build map of condition statuses
	conditionStatus := make(map[string]bool)
	for _, c := range conditions {
		cond, ok := c.(map[string]any)
		if !ok {
			continue
		}
		condType, _ := cond["type"].(string)
		condStatus, _ := cond["status"].(string)
		conditionStatus[condType] = condStatus == "True"
	}

	// Count ready gates
	ready := 0
	for _, rg := range readinessGates {
		gate, ok := rg.(map[string]any)
		if !ok {
			continue
		}
		condType, _ := gate["conditionType"].(string)
		if conditionStatus[condType] {
			ready++
		}
	}

	return fmt.Sprintf("%d/%d", ready, len(readinessGates))
}

// extractScoutMetric extracts a metric value from _scout_metrics enrichment.
func (p *PodExtractor) extractScoutMetric(obj map[string]any, metricName string) string {
	metrics, ok := obj["_scout_metrics"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	value, ok := metrics[metricName].(string)
	if !ok {
		return UnknownValue
	}
	return value
}

// extractResourceTotals extracts sum of CPU and memory requests/limits.
func (p *PodExtractor) extractResourceTotals(obj map[string]any) (cpuReq, cpuLim, memReq, memLim string) {
	cpuReq, cpuLim, memReq, memLim = NoneValue, NoneValue, NoneValue, NoneValue

	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return
	}

	containers, ok := spec["containers"].([]any)
	if !ok {
		return
	}

	var cpuReqParts, cpuLimParts, memReqParts, memLimParts []string

	for _, c := range containers {
		requestCPU, requestMemory := containerResourceValues(c, "requests")
		limitCPU, limitMemory := containerResourceValues(c, "limits")
		cpuReqParts = appendIfPresent(cpuReqParts, requestCPU)
		memReqParts = appendIfPresent(memReqParts, requestMemory)
		cpuLimParts = appendIfPresent(cpuLimParts, limitCPU)
		memLimParts = appendIfPresent(memLimParts, limitMemory)
	}

	// Sum quantities using proper Kubernetes Quantity parsing
	cpuReq = SumCPU(cpuReqParts)
	cpuLim = SumCPU(cpuLimParts)
	memReq = SumMemory(memReqParts)
	memLim = SumMemory(memLimParts)

	return
}

func containerResourceValues(value any, category string) (cpu, memory string) {
	container, _ := value.(map[string]any)
	resources, _ := container["resources"].(map[string]any)
	values, _ := resources[category].(map[string]any)
	cpu, _ = values["cpu"].(string)
	memory, _ = values["memory"].(string)
	return cpu, memory
}

func appendIfPresent(values []string, value string) []string {
	if value == "" {
		return values
	}
	return append(values, value)
}

// extractCustomResources extracts non-standard resources (GPU, hugepages, etc.)
func (p *PodExtractor) extractCustomResources(obj map[string]any) map[string]string {
	result := make(map[string]string)

	spec, ok := obj["spec"].(map[string]any)
	if !ok {
		return result
	}

	containers, ok := spec["containers"].([]any)
	if !ok {
		return result
	}

	reqTotals := customResourceTotals(containers, "requests")
	limTotals := customResourceTotals(containers, "limits")

	// Build result map
	// Sort keys for consistent output
	allKeys := make(map[string]bool)
	for k := range reqTotals {
		allKeys[k] = true
	}
	for k := range limTotals {
		allKeys[k] = true
	}

	sortedKeys := make([]string, 0, len(allKeys))
	for k := range allKeys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	for _, name := range sortedKeys {
		if reqs, ok := reqTotals[name]; ok {
			result[name+"_req"] = SumQuantity(reqs)
		}
		if lims, ok := limTotals[name]; ok {
			result[name+"_lim"] = SumQuantity(lims)
		}
	}

	return result
}

func customResourceTotals(containers []any, category string) map[string][]string {
	totals := make(map[string][]string)
	for _, value := range containers {
		container, _ := value.(map[string]any)
		resources, _ := container["resources"].(map[string]any)
		quantities, _ := resources[category].(map[string]any)
		for name, value := range quantities {
			if isStandardResource(name) {
				continue
			}
			if quantity := customResourceQuantity(value); quantity != "" {
				totals[name] = append(totals[name], quantity)
			}
		}
	}
	return totals
}

func customResourceQuantity(value any) string {
	if quantity, ok := value.(string); ok && quantity != "" {
		return quantity
	}
	if quantity, ok := numberText(value); ok {
		return quantity
	}
	return ""
}

// isStandardResource checks if a resource name is standard (cpu, memory, etc.)
func isStandardResource(name string) bool {
	if standardResources[name] {
		return true
	}
	// Check hugepages prefix
	if strings.HasPrefix(name, "hugepages-") {
		return true
	}
	return false
}
