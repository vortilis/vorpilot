// cloud_gcp_version.go — the gcloud versions the wizard needs. It writes
// entries with `gcloud container clusters get-credentials --location`, which
// came in gcloud 428.0.0 (2023-04-25), and, for a cluster reached by its DNS
// endpoint, --dns-endpoint, which came in 496.0.0 (2024-10-08).
//
// Older than the first, Google Cloud is not ready on the first step; between
// the two, it is, with a warning, and a cluster that needs --dns-endpoint is
// listed marked (CloudCluster.NeedsNewerTool) and cannot be chosen. A write
// refuses such a cluster too, in words, rather than with gcloud's
// "unrecognized arguments".
//
// The version is the one `gcloud --version` said last, failed reads too: the
// first step reads it afresh (Check again, after an update); a listing or a
// write reads it again once it is older than gcloudVersionTTL, so a sync
// after an update sees the new gcloud without the wizard.
package backend

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The first gcloud versions with get-credentials' flags (major version).
const (
	gcloudLocationMajor    = 428
	gcloudDNSEndpointMajor = 496
)

// gcloudVersionTTL is how long a read version stands for listings and writes.
const gcloudVersionTTL = 5 * time.Minute

// gcloudMajor is the major number of a gcloud version ("590.0.0" is 590);
// false for a version it cannot read.
func gcloudMajor(version string) (int, bool) {
	major, _, _ := strings.Cut(strings.TrimSpace(version), ".")
	n, err := strconv.Atoi(major)
	return n, err == nil && n > 0
}

// readVersions runs `gcloud --version` and keeps the SDK's version, "" when
// it cannot run; nil then.
func (g *gcpCloud) readVersions(ctx context.Context, call cloudCaller) map[string]string {
	var versions map[string]string
	res, err := call(ctx, cloudCall{Tool: gcloudTool, Args: []string{"--version"}, Kind: cloudCallList})
	if err == nil && res.ExitCode == 0 {
		versions = parseGcloudVersions(string(res.Stdout))
	}
	g.mu.Lock()
	g.sdkVersion, g.versionAt = versions["Google Cloud SDK"], time.Now()
	g.mu.Unlock()
	return versions
}

// gcloudVersion is the SDK's version as last read, read again when it never
// was or is older than gcloudVersionTTL; "" when unknown.
func (g *gcpCloud) gcloudVersion(ctx context.Context, call cloudCaller) string {
	g.mu.Lock()
	version, at := g.sdkVersion, g.versionAt
	g.mu.Unlock()
	if !at.IsZero() && time.Since(at) < gcloudVersionTTL {
		return version
	}
	return g.readVersions(ctx, call)["Google Cloud SDK"]
}

// needsNewerGcloud is the gcloud version a cluster's entry needs that version
// lacks ("496.0.0"); "" when it has it, or when version is unknown (the
// write then tries).
func needsNewerGcloud(version string, dnsEndpoint bool) string {
	major, ok := gcloudMajor(version)
	switch {
	case !ok:
		return ""
	case major < gcloudLocationMajor:
		return fmt.Sprintf("%d.0.0", gcloudLocationMajor)
	case dnsEndpoint && major < gcloudDNSEndpointMajor:
		return fmt.Sprintf("%d.0.0", gcloudDNSEndpointMajor)
	}
	return ""
}

// updateHint is how this machine's gcloud is updated: by the package that
// installed it (Homebrew's cask, a Linux package, a snap, whose gcloud
// refuses to update itself), else by gcloud's own updater.
func (g *gcpCloud) updateHint() string {
	dir := filepath.ToSlash(g.gcloudDir())
	switch {
	case strings.Contains(dir, "/Caskroom/"):
		return "brew upgrade --cask gcloud-cli"
	case strings.Contains(dir, "/snap/"):
		return "snap refresh google-cloud-cli"
	case strings.HasPrefix(dir, "/usr/lib/google-cloud-sdk/"), strings.HasPrefix(dir, "/usr/lib64/google-cloud-sdk/"):
		return "your system's package manager (package google-cloud-cli)"
	}
	return "gcloud components update"
}

// versionWarning is what the first step says of gcloud's version, and
// whether the wizard can use it at all.
func (g *gcpCloud) versionWarning(version string) (warning string, usable bool) {
	switch needs := needsNewerGcloud(version, true); {
	case needs == "":
		return "", true
	case needsNewerGcloud(version, false) != "":
		return fmt.Sprintf("gcloud %s is older than %s, which the wizard needs: update it with %s.", version, needs, g.updateHint()), false
	default:
		return fmt.Sprintf("gcloud %s cannot write the entry of a cluster reached by its DNS endpoint (that needs %s): "+
			"such clusters cannot be chosen. Update it with %s.", version, needs, g.updateHint()), true
	}
}
