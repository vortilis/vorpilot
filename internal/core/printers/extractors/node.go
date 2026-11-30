// node.go provides cell extractor for Kubernetes Nodes.
//
// Columns match kubectl get nodes output:
// - NAME, STATUS, ROLES, AGE, VERSION (default)
// - INTERNAL-IP, EXTERNAL-IP, OS-IMAGE, KERNEL-VERSION, CONTAINER-RUNTIME (wide)
//
// Reference: k8s.io/kubernetes/pkg/printers/internalversion/printers.go
package extractors

import (
	"sort"
	"strings"

	"vortilis.com/vorpilot/internal/core/printers"
)

// NodeExtractor extracts cells from core/v1 Node objects.
type NodeExtractor struct {
	columns []printers.ColumnDef
}

// NewNodeExtractor creates a new NodeExtractor.
func NewNodeExtractor() *NodeExtractor {
	return &NodeExtractor{columns: []printers.ColumnDef{
		columnDef("NAME", "string", "name", "Name of the node", 0),
		columnDef("STATUS", "string", "", "Node status (Ready, NotReady, etc.)", 0),
		columnDef("ROLES", "string", "", "Node roles (control-plane, worker, etc.)", 0),
		columnDef("AGE", "string", "date-time", "Time since creation", 0),
		columnDef("VERSION", "string", "", "Kubernetes version", 0),
		columnDef("INTERNAL-IP", "string", "", "Internal IP address", 1),
		columnDef("EXTERNAL-IP", "string", "", "External IP address", 1),
		columnDef("OS-IMAGE", "string", "", "OS image", 1),
		columnDef("KERNEL-VERSION", "string", "", "Kernel version", 1),
		columnDef("CONTAINER-RUNTIME", "string", "", "Container runtime version", 1),
	}}
}

// Columns returns the column definitions for Node.
func (n *NodeExtractor) Columns() []printers.ColumnDef {
	return n.columns
}

// Extract extracts cell values from a Node object.
func (n *NodeExtractor) Extract(obj map[string]any) printers.ExtractionResult {
	cells := make([]string, len(n.columns))

	// NAME
	cells[0] = ExtractName(obj)

	// STATUS
	cells[1] = n.extractNodeStatus(obj)

	// ROLES
	cells[2] = n.extractNodeRoles(obj)

	// AGE
	cells[3] = ExtractAge(obj)

	// VERSION
	cells[4] = ExtractString(obj, "status", "nodeInfo", "kubeletVersion")
	if cells[4] == "" {
		cells[4] = UnknownValue
	}

	// INTERNAL-IP
	cells[5] = n.extractAddress(obj, "InternalIP")

	// EXTERNAL-IP
	cells[6] = n.extractAddress(obj, "ExternalIP")

	// OS-IMAGE
	cells[7] = ExtractString(obj, "status", "nodeInfo", "osImage")
	if cells[7] == "" {
		cells[7] = UnknownValue
	}

	// KERNEL-VERSION
	cells[8] = ExtractString(obj, "status", "nodeInfo", "kernelVersion")
	if cells[8] == "" {
		cells[8] = UnknownValue
	}

	// CONTAINER-RUNTIME
	cells[9] = ExtractString(obj, "status", "nodeInfo", "containerRuntimeVersion")
	if cells[9] == "" {
		cells[9] = UnknownValue
	}

	return printers.ExtractionResult{
		Cells:             cells,
		CustomResources:   nil,
		StructuredData:    n.buildNodeStructuredData(obj),
		CreationTimestamp: ExtractCreationTimestamp(obj),
	}
}

// buildNodeStructuredData returns labels + timestamps + taints.
// Uses BuildStructuredData as base (labels + timestamps), then adds taints.
func (n *NodeExtractor) buildNodeStructuredData(obj map[string]any) map[string]any {
	result := BuildStructuredData(obj) // labels + timestamps

	if spec, ok := obj["spec"].(map[string]any); ok {
		if taints, ok := spec["taints"].([]any); ok && len(taints) > 0 {
			if result == nil {
				result = map[string]any{}
			}
			result["taints"] = taints
		}
	}

	return result
}

// extractNodeStatus extracts the node status from conditions.
func (n *NodeExtractor) extractNodeStatus(obj map[string]any) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return UnknownValue
	}

	conditions, ok := status["conditions"].([]any)
	if !ok {
		return UnknownValue
	}

	// Build status string based on conditions
	var statusParts []string
	readyStatus := ""

	for _, condition := range conditions {
		ready, problem := classifyNodeCondition(condition)
		if ready != "" {
			readyStatus = ready
		}
		if problem != "" {
			statusParts = append(statusParts, problem)
		}
	}

	// Check for unschedulable
	spec, ok := obj["spec"].(map[string]any)
	if ok {
		unschedulable, _ := spec["unschedulable"].(bool)
		if unschedulable {
			statusParts = append(statusParts, "SchedulingDisabled")
		}
	}

	if readyStatus == "" {
		return UnknownValue
	}

	if len(statusParts) > 0 {
		return readyStatus + "," + strings.Join(statusParts, ",")
	}

	return readyStatus
}

func classifyNodeCondition(value any) (ready, problem string) {
	condition, ok := value.(map[string]any)
	if !ok {
		return "", ""
	}
	conditionType, _ := condition["type"].(string)
	conditionStatus, _ := condition["status"].(string)
	if conditionType == "Ready" {
		if conditionStatus == "True" {
			return "Ready", ""
		}
		return "NotReady", ""
	}
	if conditionStatus != "True" {
		return "", ""
	}
	switch conditionType {
	case "MemoryPressure", "DiskPressure", "PIDPressure", "NetworkUnavailable":
		return "", conditionType
	default:
		return "", ""
	}
}

// extractNodeRoles extracts roles from node labels.
func (n *NodeExtractor) extractNodeRoles(obj map[string]any) string {
	metadata, ok := obj["metadata"].(map[string]any)
	if !ok {
		return NoneValue
	}

	labels, ok := metadata["labels"].(map[string]any)
	if !ok {
		return NoneValue
	}

	var roles []string
	for label := range labels {
		// Look for node-role.kubernetes.io/<role> labels
		if strings.HasPrefix(label, "node-role.kubernetes.io/") {
			role := strings.TrimPrefix(label, "node-role.kubernetes.io/")
			if role != "" {
				roles = append(roles, role)
			}
		}
	}

	if len(roles) == 0 {
		return NoneValue
	}

	// Sort for consistent output
	sort.Strings(roles)
	return strings.Join(roles, ",")
}

// extractAddress extracts a specific address type from node status.
func (n *NodeExtractor) extractAddress(obj map[string]any, addressType string) string {
	status, ok := obj["status"].(map[string]any)
	if !ok {
		return NoneValue
	}

	addresses, ok := status["addresses"].([]any)
	if !ok {
		return NoneValue
	}

	for _, addr := range addresses {
		addrMap, ok := addr.(map[string]any)
		if !ok {
			continue
		}

		addrType, _ := addrMap["type"].(string)
		if addrType == addressType {
			address, _ := addrMap["address"].(string)
			if address != "" {
				return address
			}
		}
	}

	return NoneValue
}
