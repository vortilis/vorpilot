// kubefeatures_test.go — WatchListClient is off for the process unless its
// variable is set; every other gate is client-go's.
package kubefeatures

import (
	"os"
	"testing"

	clientfeatures "k8s.io/client-go/features"
)

type stubGates map[clientfeatures.Feature]bool

func (s stubGates) Enabled(key clientfeatures.Feature) bool { return s[key] }

func TestGates_WatchListOffUnlessVariableSet(t *testing.T) {
	const other clientfeatures.Feature = "InformerResourceVersion"
	base := stubGates{clientfeatures.WatchListClient: true, other: true}

	if (gates{base: base}).Enabled(clientfeatures.WatchListClient) {
		t.Fatal("WatchListClient on without its variable")
	}
	if !(gates{base: base, watchListExplicit: true}).Enabled(clientfeatures.WatchListClient) {
		t.Fatal("an explicit variable must reach client-go's gates")
	}
	if (gates{base: stubGates{}, watchListExplicit: true}).Enabled(clientfeatures.WatchListClient) {
		t.Fatal("an explicit variable that turns the gate off must stay off")
	}
	if !(gates{base: base}).Enabled(other) {
		t.Fatal("another feature must keep client-go's value")
	}
}

func TestInit_InstallsGates(t *testing.T) {
	if _, set := os.LookupEnv(watchListEnv); set {
		t.Skipf("%s is set in this environment", watchListEnv)
	}
	if clientfeatures.FeatureGates().Enabled(clientfeatures.WatchListClient) {
		t.Fatal("WatchListClient is on for the process")
	}
}
