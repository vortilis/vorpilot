// Package nodeprice estimates what a cloud node costs per hour, from its labels
// and the public prices built into the binary (table.go). Nothing is fetched at
// run time.
//
// It is the price of the machine alone: no discounts or commitments, disks,
// network, management fees or licences. A node whose price would be a guess has
// none, with the reason (Gap): a sum that silently misses a part is worse than
// one that says so.
//
//   - A machine type has one price per region, in the table. GPUs are in it on
//     AWS and Azure, and on Google's A and G machines.
//   - A Google custom machine is priced by its vCPUs and GiBs.
//   - Google's N1 machines take GPUs apart from the type: their price is added.
package nodeprice

import (
	"regexp"
	"strconv"
	"strings"
)

// Cloud is a provider whose prices are in the table.
type Cloud string

const (
	AWS   Cloud = "aws"
	Azure Cloud = "azure"
	GCP   Cloud = "gcp"
)

// Gap is why a node has no price.
type Gap int

const (
	// GapNone: it has one.
	GapNone Gap = iota
	// GapNotCloud: no node of a cloud the table has; it costs nothing here.
	GapNotCloud
	// GapUnknownType: its machine type or region is not in the table, or has
	// a part with no public rate (a custom machine's extended memory).
	GapUnknownType
	// GapWindows: the table has the prices with Linux.
	GapWindows
	// GapBilledByPod: the cloud bills its pods, not the node (GKE Autopilot,
	// EKS Fargate, virtual nodes).
	GapBilledByPod
	// GapLocalZone: an AWS Local or Wavelength Zone, dearer than its region.
	GapLocalZone
	// GapSpot: a spot node of a type with no spot price in the table.
	GapSpot
	// GapGPU: a GPU whose model, number or price is not known.
	GapGPU
)

// Node is what a price depends on.
type Node struct {
	Name       string
	ProviderID string // spec.providerID
	Labels     map[string]string
	GPUs       int64 // the capacity of nvidia.com/gpu
}

// Price is a node's estimated price, or why there is none.
type Price struct {
	PerHour float64 // USD; 0 with a Gap
	Spot    bool
	Gap     Gap
}

const (
	labelInstanceType       = "node.kubernetes.io/instance-type"
	labelInstanceTypeLegacy = "beta.kubernetes.io/instance-type"
	labelRegion             = "topology.kubernetes.io/region"
	labelRegionLegacy       = "failure-domain.beta.kubernetes.io/region"
	labelZone               = "topology.kubernetes.io/zone"
	labelZoneLegacy         = "failure-domain.beta.kubernetes.io/zone"
	labelOS                 = "kubernetes.io/os"
	labelEKSComputeType     = "eks.amazonaws.com/compute-type"
	labelVirtualKubelet     = "type"
	labelGKEAccelerator     = "cloud.google.com/gke-accelerator"
	labelGKEGPUCount        = "cloud.google.com/gke-accelerator-count"
	labelGKEGPUClients      = "cloud.google.com/gke-max-shared-clients-per-gpu"
	labelNvidiaGPUCount     = "nvidia.com/gpu.count"

	// autopilotPrefix starts the name of every node GKE Autopilot manages, in
	// Standard clusters too.
	autopilotPrefix = "gk3-"
)

// spotLabels are the ways a spot (or preemptible) node says so.
var spotLabels = map[string][]string{
	"cloud.google.com/gke-spot":             {"true"},
	"cloud.google.com/gke-preemptible":      {"true"},
	"cloud.google.com/gke-provisioning":     {"spot", "preemptible"},
	"eks.amazonaws.com/capacitytype":        {"spot"},
	"karpenter.sh/capacity-type":            {"spot"},
	"kubernetes.azure.com/scalesetpriority": {"spot"},
}

// Book prices nodes. It keeps the regions it read, so make one per list of
// nodes and let it go: a region is small and quick to read. Not for use by
// several goroutines.
type Book struct {
	regions map[string]region
	date    string
}

func NewBook() *Book {
	return &Book{regions: make(map[string]region)}
}

// Date is the day ("2026-12-17") of the oldest prices given out; "" for none.
func (b *Book) Date() string { return b.date }

// Price estimates what node costs. The error is a broken table, not an unknown
// price.
func (b *Book) Price(node Node) (Price, error) {
	cloud := cloudOf(node.ProviderID)
	regionName, zone := placeOf(cloud, node)
	price := Price{Spot: isSpot(node.Labels), Gap: gapOf(cloud, node, regionName, zone)}
	if price.Gap != GapNone {
		return price, nil
	}
	prices, err := b.region(cloud, regionName)
	if err != nil {
		return Price{}, err
	}
	machine := strings.ToLower(firstOf(node.Labels, labelInstanceType, labelInstanceTypeLegacy))
	perHour, known := machineRate(cloud, prices, machine, price.Spot)
	switch {
	case !known:
		price.Gap = GapUnknownType
		return price, nil
	case perHour == 0:
		price.Gap = GapUnknownType
		if price.Spot {
			price.Gap = GapSpot
		}
		return price, nil
	}
	gpus := 0.0
	if cloud == GCP && isN1(machine) && (node.GPUs > 0 || node.Labels[labelGKEAccelerator] != "") {
		if gpus = n1GPURate(prices, node, price.Spot); gpus == 0 {
			price.Gap = GapGPU
			return price, nil
		}
	}
	price.PerHour = perHour + gpus
	return price, b.used(cloud, gpus > 0)
}

// gapOf is why a node has no price whatever its machine type.
func gapOf(cloud Cloud, node Node, regionName, zone string) Gap {
	switch {
	case cloud == "":
		return GapNotCloud
	case billedByPod(node):
		return GapBilledByPod
	case node.Labels[labelOS] == "windows":
		return GapWindows
	case cloud == AWS && zone != "" && !isZoneOf(regionName, zone):
		return GapLocalZone
	}
	return GapNone
}

func (b *Book) region(cloud Cloud, name string) (region, error) {
	key := string(cloud) + "/" + name
	prices, read := b.regions[key]
	if !read {
		var err error
		if prices, err = readRegion(cloud, name); err != nil {
			return nil, err
		}
		b.regions[key] = prices
	}
	return prices, nil
}

// used keeps the oldest date of the prices given out.
func (b *Book) used(cloud Cloud, gpu bool) error {
	all, err := sources()
	if err != nil {
		return err
	}
	dates := []string{all[cloud].Date}
	if gpu {
		dates = append(dates, all[cloud].GPUDate)
	}
	for _, date := range dates {
		if date != "" && (b.date == "" || date < b.date) {
			b.date = date
		}
	}
	return nil
}

// cloudOf names the cloud a node runs in by its provider ID.
func cloudOf(providerID string) Cloud {
	scheme, _, _ := strings.Cut(providerID, "://")
	switch scheme {
	case "aws":
		return AWS
	case "azure":
		return Azure
	case "gce":
		return GCP
	}
	return ""
}

// IsAutopilot says by a node's name that GKE Autopilot manages it.
func IsAutopilot(name string) bool { return strings.HasPrefix(name, autopilotPrefix) }

func billedByPod(node Node) bool {
	return IsAutopilot(node.Name) ||
		node.Labels[labelEKSComputeType] == "fargate" ||
		node.Labels[labelVirtualKubelet] == "virtual-kubelet"
}

func isSpot(labels map[string]string) bool {
	for key, value := range labels {
		for _, spot := range spotLabels[strings.ToLower(key)] {
			if strings.EqualFold(value, spot) {
				return true
			}
		}
	}
	return false
}

// placeOf gives a node's region and zone, from its labels, else from the
// provider ID, which has the zone on AWS and Google: aws:///eu-west-1a/i-0…,
// gce://project/europe-west6-a/name.
func placeOf(cloud Cloud, node Node) (regionName, zone string) {
	regionName = strings.ToLower(firstOf(node.Labels, labelRegion, labelRegionLegacy))
	zone = strings.ToLower(firstOf(node.Labels, labelZone, labelZoneLegacy))
	if zone == "" && cloud != Azure {
		_, path, _ := strings.Cut(node.ProviderID, "://")
		if parts := strings.Split(path, "/"); len(parts) == 3 {
			zone = parts[1]
		}
	}
	if regionName == "" {
		switch cloud {
		case AWS:
			regionName = strings.TrimRight(zone, "abcdefghijklmnopqrstuvwxyz")
		case GCP:
			if end := strings.LastIndex(zone, "-"); end > 0 {
				regionName = zone[:end]
			}
		}
	}
	return regionName, zone
}

// isZoneOf: an ordinary AWS zone is its region and a letter; a Local or a
// Wavelength Zone has more to its name (us-west-2-lax-1a).
func isZoneOf(regionName, zone string) bool {
	letter, found := strings.CutPrefix(zone, regionName)
	return found && len(letter) == 1
}

// machineRate is the hourly price of a machine type; known is false when the
// table does not have the type, and the price is 0 when it lacks this one.
func machineRate(cloud Cloud, prices region, machine string, spot bool) (perHour float64, known bool) {
	if cloud == GCP {
		if custom, ok := parseCustom(machine); ok {
			cpu, found := prices["custom:"+custom.family+":cpu"]
			ram := prices["custom:"+custom.family+":ram"]
			if !found || cpu.of(spot) == 0 || ram.of(spot) == 0 {
				return 0, found
			}
			return custom.vcpus*cpu.of(spot) + custom.gib*ram.of(spot), true
		}
	}
	rate, known := prices[machine]
	return rate.of(spot), known
}

// customMachine is a Google custom machine type taken apart.
type customMachine struct {
	family     string
	vcpus, gib float64
}

// customType: n2-custom-8-16384 (MiB); custom-4-15360 is an N1. The ones with
// extended memory (-ext) do not match: it has a rate of its own, not known here.
var customType = regexp.MustCompile(`^(?:([a-z0-9]+)-)?custom-([a-z]+|\d+)-(\d+)$`)

// sharedCores are the vCPUs of E2's shared-core custom machines.
var sharedCores = map[string]float64{"micro": 0.25, "small": 0.5, "medium": 1}

func parseCustom(machine string) (customMachine, bool) {
	match := customType.FindStringSubmatch(machine)
	if match == nil {
		return customMachine{}, false
	}
	custom := customMachine{family: match[1]}
	if custom.family == "" {
		custom.family = "n1"
	}
	vcpus, err := strconv.ParseFloat(match[2], 64)
	if err != nil {
		vcpus = sharedCores[match[2]]
	}
	mib, err := strconv.ParseFloat(match[3], 64)
	if err != nil || vcpus == 0 {
		return customMachine{}, false
	}
	custom.vcpus, custom.gib = vcpus, mib/1024
	return custom, true
}

func isN1(machine string) bool {
	return strings.HasPrefix(machine, "n1-") || strings.HasPrefix(machine, "custom-")
}

// n1GPURate is the hourly price of the GPUs attached to an N1 node; 0 when it
// is not known.
func n1GPURate(prices region, node Node, spot bool) float64 {
	model := prices["gpu:"+strings.ToLower(node.Labels[labelGKEAccelerator])]
	return float64(n1GPUs(node)) * model.of(spot)
}

// n1GPUs counts a node's GPUs; 0 when the number makes no sense. A shared GPU
// shows as many as pods may share it, so the node's labels are asked first; none
// show at all until the driver is there.
func n1GPUs(node Node) int64 {
	count := node.GPUs
	if clients, err := strconv.ParseInt(node.Labels[labelGKEGPUClients], 10, 64); err == nil && clients > 0 {
		count /= clients
	}
	for _, label := range []string{labelNvidiaGPUCount, labelGKEGPUCount} {
		if physical, err := strconv.ParseInt(node.Labels[label], 10, 64); err == nil {
			count = physical
		}
	}
	switch count {
	case 1, 2, 4, 8: // what an N1 machine takes
		return count
	}
	return 0
}

func firstOf(labels map[string]string, keys ...string) string {
	for _, key := range keys {
		if value := labels[key]; value != "" {
			return value
		}
	}
	return ""
}
