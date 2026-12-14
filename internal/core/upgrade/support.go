// support.go: the support dates of Kubernetes and of the managed platforms,
// built into the binary (data/support.json, written by scripts/upgrade-data
// from endoflife.date), loaded together with the EKS add-ons' versions
// (addondata.go). The report shows the data's date, and the UI marks it
// stale: nothing refreshes it at run time.
package upgrade

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// Support-data products.
const (
	productKubernetes = "kubernetes"
	productEKS        = "amazon-eks"
	productGKE        = "google-kubernetes-engine"
	productAKS        = "azure-kubernetes-service"
)

//go:embed data/support.json
var supportJSON []byte

// SupportData is the embedded support dates, and the EKS add-ons' versions
// (nil: no add-on data, the component checks say so).
type SupportData struct {
	Date      time.Time
	products  map[string]*SupportProduct
	EKSAddons *AddonData
}

// SupportProduct is one product's release cycles.
type SupportProduct struct {
	ID     string
	Title  string
	Phases []string // the support phases in order ("Standard support", …)
	// Newest is the newest minor the product lists.
	Newest   Minor
	releases map[Minor]SupportRelease
}

// SupportRelease is one minor of a product.
type SupportRelease struct {
	Minor    Minor
	Released time.Time
	// Ends[i] is when Phases[i] ends; zero when the data has no date.
	Ends []time.Time
}

type supportFile struct {
	Date     string                       `json:"date"`
	Products map[string]supportFileRecord `json:"products"`
}

type supportFileRecord struct {
	Title    string               `json:"title"`
	Phases   []string             `json:"phases"`
	Releases []supportFileRelease `json:"releases"`
}

type supportFileRelease struct {
	Minor    string    `json:"minor"`
	Released *string   `json:"released"`
	Ends     []*string `json:"ends"`
}

var embeddedSupport = sync.OnceValues(func() (*SupportData, error) {
	support, err := parseSupport(supportJSON)
	if err != nil {
		return nil, err
	}
	if support.EKSAddons, err = parseAddonData(eksAddonsJSON); err != nil {
		return nil, err
	}
	return support, nil
})

// LoadSupport returns the embedded support data with the EKS add-ons'
// versions; parsed once, shared read-only.
func LoadSupport() (*SupportData, error) { return embeddedSupport() }

func parseSupport(data []byte) (*SupportData, error) {
	var file supportFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("support data: %w", err)
	}
	date, err := time.Parse(time.DateOnly, file.Date)
	if err != nil {
		return nil, fmt.Errorf("support data date: %w", err)
	}
	out := &SupportData{Date: date, products: map[string]*SupportProduct{}}
	for id, record := range file.Products {
		product := &SupportProduct{ID: id, Title: record.Title, Phases: record.Phases, releases: map[Minor]SupportRelease{}}
		for _, raw := range record.Releases {
			release, err := parseSupportRelease(raw, len(record.Phases))
			if err != nil {
				return nil, fmt.Errorf("support data %s: %w", id, err)
			}
			product.releases[release.Minor] = release
			if product.Newest.Less(release.Minor) {
				product.Newest = release.Minor
			}
		}
		out.products[id] = product
	}
	if out.products[productKubernetes] == nil {
		return nil, fmt.Errorf("support data: no %s product", productKubernetes)
	}
	return out, nil
}

// parseSupportRelease reads one release with the ends of phases phases.
func parseSupportRelease(raw supportFileRelease, phases int) (SupportRelease, error) {
	minor, ok := ParseMinor(raw.Minor)
	if !ok {
		return SupportRelease{}, fmt.Errorf("bad minor %q", raw.Minor)
	}
	release := SupportRelease{Minor: minor, Ends: make([]time.Time, phases)}
	var err error
	if release.Released, err = parseOptionalDate(raw.Released); err != nil {
		return SupportRelease{}, fmt.Errorf("%s: %w", raw.Minor, err)
	}
	for i := 0; i < phases && i < len(raw.Ends); i++ {
		if release.Ends[i], err = parseOptionalDate(raw.Ends[i]); err != nil {
			return SupportRelease{}, fmt.Errorf("%s: %w", raw.Minor, err)
		}
	}
	return release, nil
}

func parseOptionalDate(text *string) (time.Time, error) {
	if text == nil || *text == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.DateOnly, *text)
}

// Product returns a product's data (nil when absent).
func (s *SupportData) Product(id string) *SupportProduct { return s.products[id] }

// Release returns a minor of the product.
func (p *SupportProduct) Release(minor Minor) (SupportRelease, bool) {
	release, ok := p.releases[minor]
	return release, ok
}

// supportWarnBefore is how long before a phase ends the report mentions it.
const supportWarnBefore = 90 * 24 * time.Hour

// supportStatus judges a release at now: which phase it is in.
type supportStatus struct {
	phase int  // index of the phase now; len(Phases) when all ended
	known bool // false when the phase's end date is unknown
}

func (p *SupportProduct) statusOf(release SupportRelease, now time.Time) supportStatus {
	for i, end := range release.Ends {
		if end.IsZero() {
			return supportStatus{phase: i, known: false}
		}
		if now.Before(end) {
			return supportStatus{phase: i, known: true}
		}
	}
	return supportStatus{phase: len(release.Ends), known: true}
}
