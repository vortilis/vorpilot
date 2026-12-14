// componentdata_test.go: the third-party compatibility tables are whole —
// a source and a day for each, ranges in order with sane minors, a statement
// for each break and none without — and were reviewed for the API data's
// minor; their days date the rules.
package upgrade

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompatTablesAreComplete(t *testing.T) {
	tables := map[*compatTable]bool{}
	for i := range componentRules {
		rule := &componentRules[i]
		if !rule.thirdParty() {
			require.Nil(t, rule.compat, rule.id)
			continue
		}
		require.NotEmpty(t, rule.images, rule.id)
		if rule.id == clusterAutoscaler {
			require.Nil(t, rule.compat, "cluster-autoscaler follows the control plane by rule")
			continue
		}
		require.NotNil(t, rule.compat, rule.id)
		tables[rule.compat] = true
	}
	require.Len(t, compatTables, len(tables), "every rule's table is in compatTables, and no other")
	for _, table := range compatTables {
		require.True(t, tables[table], table.source)
		require.True(t, strings.HasPrefix(table.source, "https://"), table.source)
		require.NotPanics(t, func() { date(table.checked) }, table.source)
		require.NotEmpty(t, table.ranges, table.source)
		for i := range table.ranges {
			r := &table.ranges[i]
			if i > 0 {
				require.Negative(t, table.ranges[i-1].from.compare(r.from), "%s: %s after %s", table.source, r.since, table.ranges[i-1].since)
			}
			require.False(t, r.min.IsZero() && r.max.IsZero(), "%s %s declares nothing", table.source, r.since)
			if !r.min.IsZero() && !r.max.IsZero() {
				require.False(t, r.max.Less(r.min), "%s %s", table.source, r.since)
			}
			require.Equal(t, r.breaks.IsZero(), r.statement == "", "%s %s: a break and its statement go together", table.source, r.since)
			if !r.breaks.IsZero() {
				require.False(t, !r.max.IsZero() && !r.max.Less(r.breaks), "%s %s: declared where it breaks", table.source, r.since)
			}
			require.False(t, APIDataMinor.Less(r.max), "%s %s: past the data the path reaches", table.source, r.since)
		}
	}
	require.False(t, APIDataMinor.Less(clusterAutoscalerData.newest))
}

// componentDataReviewed is the minor the compatibility tables
// (componentdata.go) and cluster-autoscaler's newest release were last
// checked for.
var componentDataReviewed = Minor{Major: 1, Minor: 37}

// The tables were read with the newest minor in mind; a newer k8s.io/api asks
// for the projects' pages to be read again.
func TestComponentDataReviewedForTheAPIData(t *testing.T) {
	require.Equal(t, APIDataMinor, componentDataReviewed,
		"read the third-party components' compatibility pages (componentdata.go) for %s, then move componentDataReviewed", APIDataMinor)
}

// The oldest table's day dates the rules.
func TestComponentDataDatesTheRules(t *testing.T) {
	require.Contains(t, componentDataDates(), clusterAutoscalerData.checked)
	saved := kedaCompat.checked
	t.Cleanup(func() { kedaCompat.checked = saved })
	kedaCompat.checked = "2020-01-02"
	require.Equal(t, date("2020-01-02"), rulesDate())
}
