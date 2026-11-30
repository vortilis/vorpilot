// role_gatherer.go adds the process role to every metric a process serves.
// Metrics of one name come from several roles (the main Scout and the
// processes an extension runs beside it); the role tells them apart without
// relying on pod names. The label is added when
// the registry is gathered, so it reaches every metric the process registers,
// whoever registered it and however (a registry, a registerer handed to an
// extension, a package-level collector).
package metrics

import (
	"sort"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/proto"
)

// RoleLabel is the label naming the process role.
const RoleLabel = "role"

// MainRole is the role label of the main Scout; another process names its
// own (an extension's roles).
const MainRole = "main"

// WithRole returns a gatherer of g whose every metric carries role=role. An
// empty role returns g. A metric that already has the label keeps its own.
func WithRole(g prometheus.Gatherer, role string) prometheus.Gatherer {
	if role == "" || g == nil {
		return g
	}
	return &roleGatherer{gatherer: g, role: role}
}

type roleGatherer struct {
	gatherer prometheus.Gatherer
	role     string
}

func (r *roleGatherer) Gather() ([]*dto.MetricFamily, error) {
	families, err := r.gatherer.Gather()
	name := RoleLabel
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			if hasLabel(metric, name) {
				continue
			}
			// A new slice: the gathered pairs belong to the collectors, and
			// sorting them in their own array would reorder a series' labels.
			labels := make([]*dto.LabelPair, 0, len(metric.Label)+1)
			labels = append(labels, metric.Label...)
			labels = append(labels, &dto.LabelPair{Name: proto.String(name), Value: proto.String(r.role)})
			sort.Slice(labels, func(i, j int) bool { return labels[i].GetName() < labels[j].GetName() })
			metric.Label = labels
		}
	}
	return families, err
}

func hasLabel(metric *dto.Metric, name string) bool {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return true
		}
	}
	return false
}
