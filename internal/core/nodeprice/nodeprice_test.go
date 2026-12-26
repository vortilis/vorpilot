// nodeprice_test.go — prices against the embedded table itself, so new prices
// need no change here: a type's price is its row, a custom machine or an N1
// with GPUs is worth what its parts are.
package nodeprice

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	awsID   = "aws:///eu-west-1a/i-0123456789abcdef0"
	azureID = "azure:///subscriptions/s/resourceGroups/g/providers/Microsoft.Compute/virtualMachineScaleSets/v/virtualMachines/0"
	gcpID   = "gce://project/europe-west6-a/gke-c-pool-1a2b3c4d-x1y2"
)

func rowOf(t *testing.T, cloud Cloud, regionName, name string) rates {
	t.Helper()
	prices, err := readRegion(cloud, regionName)
	require.NoError(t, err)
	row, found := prices[name]
	require.True(t, found, "%s %s %s", cloud, regionName, name)
	return row
}

func priceOf(t *testing.T, node Node) Price {
	t.Helper()
	price, err := NewBook().Price(node)
	require.NoError(t, err)
	return price
}

// labels makes a node's labels: type, region, zone, then pairs.
func labels(machine, regionName, zone string, more ...string) map[string]string {
	out := map[string]string{labelInstanceType: machine, labelRegion: regionName, labelZone: zone, labelOS: "linux"}
	for i := 0; i < len(more); i += 2 {
		out[more[i]] = more[i+1]
	}
	return out
}

func TestPrice_ByTypeInEveryCloud(t *testing.T) {
	aws := rowOf(t, AWS, "eu-west-1", "m5.large")
	azure := rowOf(t, Azure, "westeurope", "standard_d4s_v5")
	gcp := rowOf(t, GCP, "europe-west6", "n2-standard-8")
	for name, test := range map[string]struct {
		node Node
		want Price
	}{
		"aws": {Node{ProviderID: awsID, Labels: labels("m5.large", "eu-west-1", "eu-west-1a", "eks.amazonaws.com/capacityType", "ON_DEMAND")},
			Price{PerHour: aws[0]}},
		"aws managed group, spot": {Node{ProviderID: awsID, Labels: labels("m5.large", "eu-west-1", "eu-west-1a", "eks.amazonaws.com/capacityType", "SPOT")},
			Price{PerHour: aws[1], Spot: true}},
		"karpenter spot": {Node{ProviderID: awsID, Labels: labels("m5.large", "eu-west-1", "eu-west-1a", "karpenter.sh/capacity-type", "spot")},
			Price{PerHour: aws[1], Spot: true}},
		"azure": {Node{ProviderID: azureID, Labels: labels("Standard_D4s_v5", "westeurope", "westeurope-1")},
			Price{PerHour: azure[0]}},
		"azure without zones, spot": {Node{ProviderID: azureID, Labels: labels("standard_D4s_v5", "westeurope", "0", "kubernetes.azure.com/scalesetpriority", "spot")},
			Price{PerHour: azure[1], Spot: true}},
		"google": {Node{ProviderID: gcpID, Labels: labels("n2-standard-8", "europe-west6", "europe-west6-a")},
			Price{PerHour: gcp[0]}},
		"google spot": {Node{ProviderID: gcpID, Labels: labels("n2-standard-8", "europe-west6", "europe-west6-a", "cloud.google.com/gke-spot", "true")},
			Price{PerHour: gcp[1], Spot: true}},
		"google preemptible": {Node{ProviderID: gcpID, Labels: labels("n2-standard-8", "europe-west6", "europe-west6-a", "cloud.google.com/gke-preemptible", "true")},
			Price{PerHour: gcp[1], Spot: true}},
		"google provisioning": {Node{ProviderID: gcpID, Labels: labels("n2-standard-8", "europe-west6", "europe-west6-a", "cloud.google.com/gke-provisioning", "preemptible")},
			Price{PerHour: gcp[1], Spot: true}},
		"google region from the provider ID": {Node{ProviderID: gcpID, Labels: map[string]string{labelInstanceType: "n2-standard-8"}},
			Price{PerHour: gcp[0]}},
		"aws region from the provider ID": {Node{ProviderID: awsID, Labels: map[string]string{labelInstanceTypeLegacy: "m5.large"}},
			Price{PerHour: aws[0]}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Positive(t, test.want.PerHour)
			assert.Equal(t, test.want, priceOf(t, test.node))
		})
	}
}

func TestPrice_Gaps(t *testing.T) {
	for name, test := range map[string]struct {
		node Node
		want Gap
	}{
		"own hardware":     {Node{Name: "worker-1", Labels: labels("m5.large", "eu-west-1", "eu-west-1a")}, GapNotCloud},
		"k3s":              {Node{ProviderID: "k3s://worker-1", Labels: labels("k3s", "", "")}, GapNotCloud},
		"unknown type":     {Node{ProviderID: awsID, Labels: labels("z99.large", "eu-west-1", "eu-west-1a")}, GapUnknownType},
		"unknown region":   {Node{ProviderID: awsID, Labels: labels("m5.large", "mars-1", "mars-1a")}, GapUnknownType},
		"region is a path": {Node{ProviderID: azureID, Labels: labels("m5.large", "../aws/eu-west-1", "")}, GapUnknownType},
		"no labels":        {Node{ProviderID: awsID}, GapUnknownType},
		"windows":          {Node{ProviderID: azureID, Labels: labels("Standard_D4s_v5", "westeurope", "", labelOS, "windows")}, GapWindows},
		"extended memory":  {Node{ProviderID: gcpID, Labels: labels("n2-custom-8-131072-ext", "europe-west6", "europe-west6-a")}, GapUnknownType},
		"autopilot": {Node{Name: "gk3-cluster-1-nap-1a2b3c4d-x1y2", ProviderID: gcpID,
			Labels: labels("e2-standard-4", "europe-west6", "europe-west6-a")}, GapBilledByPod},
		"fargate": {Node{ProviderID: "aws:///eu-west-1a/0123/fargate-ip-10-0-0-1.eu-west-1.compute.internal",
			Labels: map[string]string{labelEKSComputeType: "fargate"}}, GapBilledByPod},
		"virtual node":                {Node{Name: "virtual-node-aci-linux", ProviderID: azureID, Labels: map[string]string{labelVirtualKubelet: "virtual-kubelet"}}, GapBilledByPod},
		"virtual kubelet off a cloud": {Node{Labels: map[string]string{labelVirtualKubelet: "virtual-kubelet"}}, GapNotCloud},
		"local zone":                  {Node{ProviderID: "aws:///us-west-2-lax-1a/i-0", Labels: labels("m5.xlarge", "us-west-2", "us-west-2-lax-1a")}, GapLocalZone},
		"wavelength zone":             {Node{ProviderID: "aws:///us-east-1-wl1-bna-wlz-1/i-0", Labels: labels("m5.xlarge", "us-east-1", "us-east-1-wl1-bna-wlz-1")}, GapLocalZone},
		"gpu before its driver": {Node{ProviderID: gcpID,
			Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a", labelGKEAccelerator, "nvidia-tesla-t4")}, GapGPU},
		"gpu without a price": {Node{ProviderID: gcpID, GPUs: 1,
			Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a", labelGKEAccelerator, "nvidia-tesla-k80")}, GapGPU},
		"gpu without a model": {Node{ProviderID: gcpID, GPUs: 1, Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a")}, GapGPU},
		"gpu shared by other means": {Node{ProviderID: gcpID, GPUs: 10,
			Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a", labelGKEAccelerator, "nvidia-tesla-t4")}, GapGPU},
	} {
		t.Run(name, func(t *testing.T) {
			price := priceOf(t, test.node)
			assert.Equal(t, test.want, price.Gap)
			assert.Zero(t, price.PerHour)
		})
	}
}

// A spot node of a type with no spot price must not get the on-demand one.
func TestPrice_SpotWithoutASpotPrice(t *testing.T) {
	prices, err := readRegion(AWS, "eu-west-1")
	require.NoError(t, err)
	for machine, row := range prices {
		if row[0] > 0 && row[1] == 0 {
			price := priceOf(t, Node{ProviderID: awsID, Labels: labels(machine, "eu-west-1", "eu-west-1a", "karpenter.sh/capacity-type", "spot")})
			assert.Equal(t, Price{Spot: true, Gap: GapSpot}, price, machine)
			return
		}
	}
	t.Skip("every type has a spot price")
}

func TestPrice_GoogleCustomMachines(t *testing.T) {
	custom := func(machine string) float64 {
		price := priceOf(t, Node{ProviderID: gcpID, Labels: labels(machine, "europe-west6", "europe-west6-a")})
		require.Equal(t, GapNone, price.Gap, machine)
		return price.PerHour
	}
	predefined := func(name string) float64 { return rowOf(t, GCP, "europe-west6", name)[0] }

	assert.InEpsilon(t, 1.05*predefined("n2-standard-8"), custom("n2-custom-8-32768"), 0.001)
	assert.InEpsilon(t, 1.05*predefined("n2-highmem-16"), custom("n2-custom-16-131072"), 0.001)
	assert.InEpsilon(t, 1.05*predefined("n1-standard-4"), custom("custom-4-15360"), 0.001, "no family is N1")
	assert.InEpsilon(t, predefined("e2-standard-4"), custom("e2-custom-4-16384"), 0.001, "E2 has no premium")
	assert.InEpsilon(t, predefined("e2-medium"), custom("e2-custom-medium-4096"), 0.001)
	assert.InEpsilon(t, predefined("e2-micro"), custom("e2-custom-micro-1024"), 0.001)

	spot := priceOf(t, Node{ProviderID: gcpID, Labels: labels("n2-custom-8-32768", "europe-west6", "europe-west6-a", "cloud.google.com/gke-spot", "true")})
	assert.InEpsilon(t, 1.05*rowOf(t, GCP, "europe-west6", "n2-standard-8")[1], spot.PerHour, 0.001, "spot has rates of its own")
}

func TestPrice_N1WithGPUs(t *testing.T) {
	machine, gpu := rowOf(t, GCP, "europe-west6", "n1-standard-4"), rowOf(t, GCP, "europe-west6", "gpu:nvidia-tesla-t4")
	node := func(gpus int64, more ...string) Node {
		return Node{ProviderID: gcpID, GPUs: gpus,
			Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a", append(more, labelGKEAccelerator, "nvidia-tesla-t4")...)}
	}
	for name, test := range map[string]struct {
		node Node
		want float64
	}{
		"one":                      {node(1), machine[0] + gpu[0]},
		"two":                      {node(2), machine[0] + 2*gpu[0]},
		"spot":                     {node(1, "cloud.google.com/gke-spot", "true"), machine[1] + gpu[1]},
		"two, each shared by five": {node(10, labelGKEGPUClients, "5"), machine[0] + 2*gpu[0]},
		"shared by the operator":   {node(4, labelNvidiaGPUCount, "1"), machine[0] + gpu[0]},
	} {
		t.Run(name, func(t *testing.T) {
			assert.InDelta(t, test.want, priceOf(t, test.node).PerHour, 1e-9)
		})
	}

	// On the other machines the GPU is in the price of the type.
	price := priceOf(t, Node{ProviderID: gcpID, GPUs: 1,
		Labels: labels("a2-highgpu-1g", "europe-west6", "europe-west6-a", labelGKEAccelerator, "nvidia-tesla-a100")})
	assert.InDelta(t, rowOf(t, GCP, "europe-west6", "a2-highgpu-1g")[0], price.PerHour, 1e-9)
}

func TestBook_DateIsTheOldestUsed(t *testing.T) {
	all, err := sources()
	require.NoError(t, err)
	book := NewBook()
	assert.Empty(t, book.Date())
	_, err = book.Price(Node{ProviderID: gcpID, Labels: labels("n2-standard-8", "europe-west6", "europe-west6-a")})
	require.NoError(t, err)
	assert.Equal(t, all[GCP].Date, book.Date())
	_, err = book.Price(Node{ProviderID: gcpID, GPUs: 1,
		Labels: labels("n1-standard-4", "europe-west6", "europe-west6-a", labelGKEAccelerator, "nvidia-tesla-t4")})
	require.NoError(t, err)
	assert.Equal(t, min(all[GCP].Date, all[GCP].GPUDate), book.Date())
}

// Every region file reads, and no price is absurd.
func TestTable_Reads(t *testing.T) {
	for _, cloud := range []Cloud{AWS, Azure, GCP} {
		files, err := data.ReadDir("data/" + string(cloud))
		require.NoError(t, err)
		assert.Greater(t, len(files), 30, cloud)
		for _, file := range files {
			name := file.Name()[:len(file.Name())-len(".csv.gz")]
			prices, err := readRegion(cloud, name)
			require.NoError(t, err)
			assert.NotEmpty(t, prices, "%s %s", cloud, name)
			for machine, row := range prices {
				for _, price := range row {
					assert.False(t, math.IsNaN(price) || price < 0 || price > 2000, "%s %s %s: %v", cloud, name, machine, row)
				}
			}
		}
	}
}

func TestPools(t *testing.T) {
	assert.Equal(t, "cloud.google.com/gke-nodepool=blue",
		PoolOf(map[string]string{"karpenter.sh/nodepool": "spare", "cloud.google.com/gke-nodepool": "blue"}))
	assert.Empty(t, PoolOf(map[string]string{"kubernetes.io/os": "linux"}))

	for node, want := range map[string]string{
		"gke-prod-eu-blue-pool-1a2b3c4d-x1y2":     "gke-prod-eu-blue-pool",
		"gke-prod-eu-blue-pool-ffffffff-abcd":     "gke-prod-eu-blue-pool", // another zone's instance group
		"aks-spot-12345678-vmss00000a":            "aks-spot-12345678",
		"ip-10-0-1-23.eu-west-1.compute.internal": "",
		"gke-worker": "",
		"node-1":     "",
	} {
		assert.Equal(t, want, PoolInName(node), node)
	}
}
