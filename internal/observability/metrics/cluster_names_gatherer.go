// cluster_names_gatherer.go gives every metric's target_cluster the name the
// UI shows, when the registry is gathered. The application's older metrics
// (actions, nodes, degradation, pollers, informers) are labeled with the
// cluster id where they are recorded, deep in the operations; the newer ones
// (ops) with the name already. Naming at gather time reaches all of them
// without touching every call site, and a rename shows on the next scrape.
//
// ops.ClusterName of a value that is already a name is the value itself (the
// namer knows ids, not names), so named series pass unchanged. If naming would
// make two series of one family identical (two ids with one name), the series
// keeps its id: a duplicate would fail the whole scrape.
package metrics

import (
	"sort"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/proto"

	"vortilis.com/vorpilot/internal/observability/ops"
)

// WithClusterNames returns a gatherer of g whose target_cluster values are
// cluster names (ops.ClusterName). nil g returns nil.
func WithClusterNames(g prometheus.Gatherer) prometheus.Gatherer {
	if g == nil {
		return nil
	}
	return &clusterNamesGatherer{gatherer: g}
}

type clusterNamesGatherer struct {
	gatherer prometheus.Gatherer
}

func (c *clusterNamesGatherer) Gather() ([]*dto.MetricFamily, error) {
	families, err := c.gatherer.Gather()
	for _, family := range families {
		nameFamily(family)
	}
	return families, err
}

// nameFamily renames the target_cluster values of one family in place.
func nameFamily(family *dto.MetricFamily) {
	type rename struct {
		metric *dto.Metric
		label  *dto.LabelPair
		name   string
	}
	var renames []rename
	signatures := make(map[string]struct{}, len(family.GetMetric()))
	for _, metric := range family.GetMetric() {
		signatures[signature(metric, nil, "")] = struct{}{}
	}
	for _, metric := range family.GetMetric() {
		label := clusterLabel(metric)
		if label == nil {
			continue
		}
		name := ops.ClusterName(label.GetValue())
		if name == label.GetValue() {
			continue
		}
		renamed := signature(metric, label, name)
		if _, taken := signatures[renamed]; taken {
			continue
		}
		signatures[renamed] = struct{}{}
		renames = append(renames, rename{metric: metric, label: label, name: name})
	}
	// A new slice and a new pair: the gathered pairs are the collectors' own
	// (a counter writes its label pairs by pointer), so changing one in place
	// would rename the series inside the registry.
	for _, r := range renames {
		labels := make([]*dto.LabelPair, len(r.metric.Label))
		for i, label := range r.metric.Label {
			if label == r.label {
				label = &dto.LabelPair{Name: proto.String(label.GetName()), Value: proto.String(r.name)}
			}
			labels[i] = label
		}
		r.metric.Label = labels
	}
}

func clusterLabel(metric *dto.Metric) *dto.LabelPair {
	for _, label := range metric.GetLabel() {
		if label.GetName() == ops.TargetClusterLabel {
			return label
		}
	}
	return nil
}

// signature identifies a series by its labels, with replaced's value read as
// value.
func signature(metric *dto.Metric, replaced *dto.LabelPair, value string) string {
	parts := make([]string, 0, len(metric.GetLabel()))
	for _, label := range metric.GetLabel() {
		v := label.GetValue()
		if label == replaced {
			v = value
		}
		parts = append(parts, label.GetName()+"\xff"+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "\xfe")
}
