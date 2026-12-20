// cloud_gcp.go — the add-from-cloud wizard's Google Cloud provider, over
// gcloud and gke-gcloud-auth-plugin.
//
// An identity is a gcloud account (`gcloud auth list`, and the accounts the
// configurations name); every call names it with --account, so the wizard
// never changes which account or configuration gcloud uses elsewhere. A
// scope is a project. A configuration's other properties (impersonation, a
// proxy) apply only while it is gcloud's active one, to the wizard's calls
// and to the entries alike: they are shown on the identities, not undone.
//
// Entries are what `gcloud container clusters get-credentials` writes, pinned
// to the account with the plugin's --account, and to gcloud's configuration
// directory when the wizard's runs used one other than the default. The
// plugin is named as gcloud names it: its bare name when it is in PATH, else
// its path in the gcloud installation — which, for Homebrew's cask, carries
// gcloud's version and breaks on upgrade (the tools step and the written
// unit say so).
//
// The address an entry gets is the one get-credentials writes: the DNS
// endpoint when the IP endpoints are off, else the IP endpoint — or the DNS
// endpoint when the public IP is closed and the DNS endpoint takes outside
// traffic (--dns-endpoint), so the entry works from outside the network.
//
// Values from the cloud go as --flag=value, except the two gcloud takes only
// by position (a cluster's name, the account to sign in): they are checked
// against GKE's name syntax and an account's shape first.
package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/util/homedir"
)

const (
	gcpProvider     = "gcp"
	gcloudTool      = "gcloud"
	gkePlugin       = "gke-gcloud-auth-plugin"
	gcpProcessLimit = 3
)

// gcloudLockedPause is the wait before running a call again whose gcloud
// found its credential store locked.
var gcloudLockedPause = 500 * time.Millisecond

// Projections: only what the wizard reads (a cluster's masterAuth can hold a key).
const (
	gcloudConfigFormat  = "--format=json(name,is_active,properties.core.account,properties.core.project,properties.auth.impersonate_service_account,properties.proxy.type)"
	gkeClusterFormat    = "--format=json(name,location,endpoint,status,currentMasterVersion,privateClusterConfig.enablePrivateEndpoint,controlPlaneEndpointsConfig,masterAuth.clusterCaCertificate)"
	gcloudProjectFormat = "--format=json(projectId,name)"
)

var (
	// gkeClusterName is GKE's syntax of a cluster name.
	gkeClusterName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,38}[a-z0-9])?$`)
	// gkeClusterID is a GKE cluster's id (CloudCluster.ID): project, location, name.
	gkeClusterID = regexp.MustCompile(`^projects/([^/]+)/locations/([^/]+)/clusters/([^/]+)$`)
	// gkeLocation is a region or a zone: europe-west1, europe-west1-b.
	gkeLocation = regexp.MustCompile(`^[a-z]+(-[a-z]+)+[0-9]+(-[a-z])?$`)
	// gcpAccount is an account as gcloud takes one: an email, not a flag.
	gcpAccount = regexp.MustCompile(`^[^-\s@][^\s@]*@[^\s@]+$`)
	// gcpProjectID is a project id, the old domain-scoped ones too.
	gcpProjectID = regexp.MustCompile(`^([a-z0-9][-a-z0-9.]*:)?[a-z][-a-z0-9]{4,28}[a-z0-9]$`)
)

// gkeReady are the states in which a cluster has a working endpoint.
var gkeReady = map[string]bool{"RUNNING": true, "RECONCILING": true, "DEGRADED": true}

// gkeCredentialsEnv makes get-credentials write the plugin, never a
// certificate or the application-default credentials.
var gkeCredentialsEnv = []string{
	"USE_GKE_GCLOUD_AUTH_PLUGIN=True",
	"CLOUDSDK_CONTAINER_USE_CLIENT_CERTIFICATE=false",
	"CLOUDSDK_CONTAINER_USE_APPLICATION_DEFAULT_CREDENTIALS=false",
}

// gcpSignInTexts are what gcloud says when the account must sign in again.
var gcpSignInTexts = []string{
	"gcloud auth login",
	"gcloud auth activate-service-account",
	"problem refreshing your current auth tokens",
	"problem refreshing auth tokens for account",
	"problem reauthenticating",
	"does not have any valid credentials",
}

// gcpCloud is the Google Cloud provider.
type gcpCloud struct {
	lookPath func(string) (string, error)

	mu sync.Mutex
	// sdkVersion is gcloud's version as `gcloud --version` said it at
	// versionAt (cloud_gcp_version.go); "" when it did not say. A zero
	// versionAt: never read.
	sdkVersion string
	versionAt  time.Time
}

func newGCPCloud() *gcpCloud {
	return &gcpCloud{lookPath: exec.LookPath}
}

func (g *gcpCloud) processLimit() int { return gcpProcessLimit }

func (g *gcpCloud) plugins() []string { return []string{gkePlugin} }

// info finds gcloud and the plugin: in PATH, only in the gcloud installation
// (usable, with a warning), or missing; and whether gcloud's version will do
// (cloud_gcp_version.go).
func (g *gcpCloud) info(ctx context.Context, call cloudCaller) CloudProviderInfo {
	sdk := CloudTool{Name: gcloudTool, Hint: "Install the Google Cloud CLI: https://cloud.google.com/sdk/docs/install"}
	plugin := CloudTool{Name: gkePlugin, Hint: "gcloud components install gke-gcloud-auth-plugin (or your system's package of it)"}
	usable := true
	if versions := g.readVersions(ctx, call); versions != nil {
		sdk.Found, sdk.Version = true, versions["Google Cloud SDK"]
		plugin.Version = versions[gkePlugin]
		sdk.Warning, usable = g.versionWarning(sdk.Version)
	}
	_, pathErr := g.lookPath(gkePlugin)
	switch {
	case pathErr == nil:
		plugin.Found = true
	case sdk.Found && plugin.Version != "":
		plugin.Found, plugin.Warning = true, g.sdkOnlyWarning()
	}
	return CloudProviderInfo{
		Provider: gcpProvider, Label: "Google Cloud",
		Tools: []CloudTool{sdk, plugin}, Ready: sdk.Found && plugin.Found && usable,
	}
}

// parseGcloudVersions reads `gcloud --version`: "Google Cloud SDK <v>", then
// a line per component, "<name> <version>".
func parseGcloudVersions(out string) map[string]string {
	versions := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "Google Cloud SDK "); ok {
			versions["Google Cloud SDK"] = v
			continue
		}
		if fields := strings.Fields(line); len(fields) == 2 {
			versions[fields[0]] = fields[1]
		}
	}
	return versions
}

// sdkOnlyWarning says the plugin will be named by its path in the gcloud
// installation, and how to put it in PATH.
func (g *gcpCloud) sdkOnlyWarning() string {
	where := firstNonEmpty(g.gcloudDir(), "the gcloud installation")
	text := fmt.Sprintf("%s is installed with gcloud but is not in the app's PATH: entries will run it from %s.", gkePlugin, where)
	if versionedPath(filepath.Join(where, gkePlugin)) {
		text += " That path has gcloud's version in it, so the entries stop working when gcloud is upgraded."
	}
	switch {
	case strings.Contains(filepath.ToSlash(where), "/Caskroom/"):
		return text + ` Add source "$(brew --prefix)/share/google-cloud-sdk/path.zsh.inc" to your shell's startup file and restart VorPilot.`
	case runtime.GOOS == "windows":
		return text + " Add that directory to your user's Path in the system settings and restart VorPilot."
	}
	return text + " Add that directory to PATH in your shell's startup file and restart VorPilot."
}

// gcloudDir is the directory gcloud is installed in, links resolved when
// they can be; "" when gcloud is not found.
func (g *gcpCloud) gcloudDir() string {
	bin, err := g.lookPath(gcloudTool)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(bin); err == nil {
		bin = real
	}
	return filepath.Dir(bin)
}

// gcloud runs a gcloud call; a run that exits non-zero is classified.
func gcloud(ctx context.Context, call cloudCaller, c cloudCall) (cloudResult, error) {
	return gcloudRetrying(ctx, call, c, func() {})
}

// gcloudRetrying runs a gcloud call, once more after a pause when gcloud
// found its credential store locked (another gcloud of the wizard writing
// it); beforeRetry undoes what the first run left. A run that exits non-zero
// is classified.
func gcloudRetrying(ctx context.Context, call cloudCaller, c cloudCall, beforeRetry func()) (cloudResult, error) {
	c.Tool = gcloudTool
	for attempt := 0; ; attempt++ {
		res, err := call(ctx, c)
		if err != nil {
			return res, err
		}
		if res.ExitCode == 0 {
			return res, nil
		}
		if attempt > 0 || !strings.Contains(res.Stderr, "database is locked") {
			return res, classifyGcloud(res.Stderr)
		}
		beforeRetry()
		select {
		case <-ctx.Done():
			return res, errCloudCancelled
		case <-time.After(gcloudLockedPause):
		}
	}
}

// gcloudJSON runs a gcloud call and decodes what it printed into out.
func gcloudJSON(ctx context.Context, call cloudCaller, c cloudCall, out any) error {
	res, err := gcloud(ctx, call, c)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(res.Stdout, out); err != nil {
		return cloudFailure("gcloud printed something the wizard cannot read")
	}
	return nil
}

// gcloudAccount is an entry of `gcloud auth list`.
type gcloudAccount struct {
	Account string `json:"account"`
	Status  string `json:"status"`
}

// gcloudConfiguration is an entry of `gcloud config configurations list`.
type gcloudConfiguration struct {
	Name       string `json:"name"`
	IsActive   bool   `json:"is_active"`
	Properties struct {
		Core struct {
			Account string `json:"account"`
			Project string `json:"project"`
		} `json:"core"`
		Auth struct {
			Impersonate string `json:"impersonate_service_account"`
		} `json:"auth"`
		Proxy struct {
			Type string `json:"type"`
		} `json:"proxy"`
	} `json:"properties"`
}

// configurations lists gcloud's configurations; nil when it cannot.
func (g *gcpCloud) configurations(ctx context.Context, call cloudCaller) []gcloudConfiguration {
	var configs []gcloudConfiguration
	args := []string{"config", "configurations", "list", gcloudConfigFormat}
	if err := gcloudJSON(ctx, call, cloudCall{Args: args, Kind: cloudCallList}, &configs); err != nil {
		return nil
	}
	return configs
}

// identities are the accounts gcloud holds and those its configurations name.
func (g *gcpCloud) identities(ctx context.Context, call cloudCaller, shell map[string]string) (CloudIdentities, error) {
	var accounts []gcloudAccount
	if err := gcloudJSON(ctx, call, cloudCall{Args: []string{"auth", "list", "--format=json"}, Kind: cloudCallList}, &accounts); err != nil {
		return CloudIdentities{}, err
	}
	return CloudIdentities{Identities: gcpIdentities(accounts, g.configurations(ctx, call), shell["CLOUDSDK_ACTIVE_CONFIG_NAME"])}, nil
}

// gcpIdentities makes the identities: people first, then service accounts,
// each by name. The default is the account of the configuration the shell
// names, else of the active one, else gcloud's active account. The active
// configuration's impersonation and proxy go on every identity as notes.
func gcpIdentities(accounts []gcloudAccount, configs []gcloudConfiguration, shellConfig string) []CloudIdentity {
	seen := map[string]bool{}
	var ids []string
	add := func(account string) {
		if account != "" && !seen[account] {
			seen[account] = true
			ids = append(ids, account)
		}
	}
	fallback := ""
	for _, a := range accounts {
		add(a.Account)
		if a.Status == "ACTIVE" {
			fallback = a.Account
		}
	}
	var notes []string
	byShell, byActive := "", ""
	for _, c := range configs {
		add(c.Properties.Core.Account)
		if c.Name == shellConfig {
			byShell = c.Properties.Core.Account
		}
		if c.IsActive {
			byActive = c.Properties.Core.Account
			notes = gcpConfigNotes(c)
		}
	}
	def := firstNonEmpty(byShell, byActive, fallback)
	identities := make([]CloudIdentity, 0, len(ids))
	for _, id := range ids {
		identities = append(identities, CloudIdentity{
			ID: id, Label: id, Default: id == def, Kind: gcpIdentityKind(id), Notes: notes,
		})
	}
	sort.SliceStable(identities, func(i, j int) bool {
		if identities[i].Kind != identities[j].Kind {
			return identities[i].Kind == cloudIdentityUser
		}
		return identities[i].ID < identities[j].ID
	})
	return identities
}

// gcpConfigNotes are what the active configuration changes for every account.
func gcpConfigNotes(c gcloudConfiguration) []string {
	var notes []string
	if sa := c.Properties.Auth.Impersonate; sa != "" {
		notes = append(notes, fmt.Sprintf("acts as %s (impersonation in gcloud's active configuration %q)", sa, c.Name))
	}
	if c.Properties.Proxy.Type != "" {
		notes = append(notes, fmt.Sprintf("goes through a proxy (gcloud's active configuration %q)", c.Name))
	}
	return notes
}

// gcpIdentityKind tells a service account (it signs in with a key) from a person.
func gcpIdentityKind(account string) string {
	if strings.HasSuffix(strings.ToLower(account), ".gserviceaccount.com") {
		return cloudIdentityService
	}
	return cloudIdentityUser
}

// checkSignIn lists one project: a refusal of access still means signed in.
func (g *gcpCloud) checkSignIn(ctx context.Context, call cloudCaller, identity string) error {
	args := []string{"projects", "list", "--limit=1", "--account=" + identity, "--format=json(projectId)"}
	_, err := gcloud(ctx, call, cloudCall{Args: args, Kind: cloudCallList})
	if class, _ := classifyError(err); class == cloudClassAccessDenied || class == cloudClassAPIDisabled {
		return nil
	}
	return err
}

// gcloudProject is an entry of `gcloud projects list`.
type gcloudProject struct {
	ID   string `json:"projectId"`
	Name string `json:"name"`
}

// scopes are identity's active projects, and the projects its configurations name.
func (g *gcpCloud) scopes(ctx context.Context, call cloudCaller, identity string, _ map[string]string) ([]CloudScope, error) {
	var projects []gcloudProject
	args := []string{"projects", "list", "--account=" + identity, "--filter=lifecycleState:ACTIVE", gcloudProjectFormat}
	if err := gcloudJSON(ctx, call, cloudCall{Args: args, Kind: cloudCallScopes}, &projects); err != nil {
		return nil, err
	}
	return gcpScopes(projects, g.configurations(ctx, call), identity), nil
}

// gcpScopes are the projects by id, plus those of identity's configurations
// the list lacks (the account may see them through no listing permission).
func gcpScopes(projects []gcloudProject, configs []gcloudConfiguration, identity string) []CloudScope {
	byID := map[string]CloudScope{}
	for _, p := range projects {
		scope := CloudScope{ID: p.ID, Label: p.ID}
		if p.Name != "" && p.Name != p.ID {
			scope.Detail = p.Name
		}
		byID[p.ID] = scope
	}
	for _, c := range configs {
		project := c.Properties.Core.Project
		if project == "" || c.Properties.Core.Account != identity {
			continue
		}
		if _, ok := byID[project]; !ok {
			byID[project] = CloudScope{ID: project, Label: project, Detail: fmt.Sprintf("from gcloud configuration %q", c.Name)}
		}
	}
	scopes := make([]CloudScope, 0, len(byID))
	for _, s := range byID {
		scopes = append(scopes, s)
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].ID < scopes[j].ID })
	return scopes
}

// gkeCluster is an entry of `gcloud container clusters list`, as projected.
type gkeCluster struct {
	Name                 string `json:"name"`
	Location             string `json:"location"`
	Endpoint             string `json:"endpoint"`
	Status               string `json:"status"`
	CurrentMasterVersion string `json:"currentMasterVersion"`
	PrivateClusterConfig *struct {
		EnablePrivateEndpoint bool `json:"enablePrivateEndpoint"`
	} `json:"privateClusterConfig"`
	ControlPlaneEndpointsConfig *struct {
		DNSEndpointConfig *struct {
			Endpoint             string `json:"endpoint"`
			AllowExternalTraffic *bool  `json:"allowExternalTraffic"`
		} `json:"dnsEndpointConfig"`
		IPEndpointsConfig *struct {
			Enabled              *bool `json:"enabled"`
			EnablePublicEndpoint *bool `json:"enablePublicEndpoint"`
		} `json:"ipEndpointsConfig"`
	} `json:"controlPlaneEndpointsConfig"`
	// MasterAuth's CA lets a sync tell an entry whose CA changed (an entry by
	// the DNS endpoint has none: it is checked by public roots).
	MasterAuth *struct {
		ClusterCaCertificate string `json:"clusterCaCertificate"`
	} `json:"masterAuth"`
}

// clusters lists project's clusters. An incomplete list (a location did not
// answer: gcloud warns and exits 0) comes back with an incomplete error.
func (g *gcpCloud) clusters(ctx context.Context, call cloudCaller, identity, project string) ([]CloudCluster, error) {
	if !gcpProjectID.MatchString(project) {
		return nil, cloudFailure("%q is not a Google Cloud project id", project)
	}
	args := []string{"container", "clusters", "list", "--project=" + project, "--account=" + identity, gkeClusterFormat}
	res, err := gcloud(ctx, call, cloudCall{Args: args, Kind: cloudCallList})
	if err != nil {
		return nil, err
	}
	var listed []gkeCluster
	if err := json.Unmarshal(res.Stdout, &listed); err != nil {
		return nil, cloudFailure("gcloud printed a cluster list the wizard cannot read")
	}
	version := g.gcloudVersion(ctx, call)
	clusters := make([]CloudCluster, 0, len(listed))
	for _, c := range listed {
		cluster := c.cluster(project)
		if needs := needsNewerGcloud(version, usesDNSEndpoint(cluster.Server)); needs != "" {
			cluster.NeedsNewerTool = gcloudTool + " " + needs
		}
		clusters = append(clusters, cluster)
	}
	if line := gcloudLine(res.Stderr, "List results may be incomplete"); line != "" {
		return clusters, &cloudError{Class: cloudClassIncomplete, Message: line}
	}
	return clusters, nil
}

// cluster is c as the wizard lists it.
func (c gkeCluster) cluster(project string) CloudCluster {
	server, private := c.address()
	cluster := CloudCluster{
		Provider: gcpProvider, Scope: project, Region: c.Location, Name: c.Name, Account: project,
		ID:     fmt.Sprintf("projects/%s/locations/%s/clusters/%s", project, c.Location, c.Name),
		Server: server, Version: c.CurrentMasterVersion, Status: c.Status,
		PrivateOnly: private, NotReady: !gkeReady[c.Status] || server == "",
	}
	if c.MasterAuth != nil {
		cluster.CA = decodeCA(c.MasterAuth.ClusterCaCertificate)
	}
	return cluster
}

// exists asks whether the cluster of id is still there, as the account sees
// it. The id's project must be scope, the project the list asked.
func (g *gcpCloud) exists(ctx context.Context, call cloudCaller, identity, scope, id string) (bool, error) {
	m := gkeClusterID.FindStringSubmatch(id)
	if m == nil || !gcpProjectID.MatchString(m[1]) || !gkeClusterName.MatchString(m[3]) || !gkeLocation.MatchString(m[2]) {
		return false, cloudFailure("%q is not the id of a GKE cluster", id)
	}
	if !gcpAccount.MatchString(identity) {
		return false, cloudFailure("%q is not an account gcloud takes", identity)
	}
	if m[1] != scope {
		return false, cloudFailure("the cluster is in project %s, not in %s", m[1], scope)
	}
	args := []string{
		"container", "clusters", "describe", m[3], "--location=" + m[2], "--project=" + m[1],
		"--account=" + identity, "--format=json(name)",
	}
	_, err := gcloud(ctx, call, cloudCall{Args: args, Kind: cloudCallList})
	if class, _ := classifyError(err); class == cloudClassNotFound {
		return false, nil
	}
	return err == nil, err
}

// address is the server an entry of c gets (the file comment), and whether
// it is reachable only from the cloud's network; "" when there is none.
func (c gkeCluster) address() (string, bool) {
	dns, dnsOpen := "", false
	ipMode, publicClosed := true, c.PrivateClusterConfig != nil && c.PrivateClusterConfig.EnablePrivateEndpoint
	if cfg := c.ControlPlaneEndpointsConfig; cfg != nil {
		if d := cfg.DNSEndpointConfig; d != nil && d.Endpoint != "" {
			dns, dnsOpen = d.Endpoint, d.AllowExternalTraffic != nil && *d.AllowExternalTraffic
		}
		if ip := cfg.IPEndpointsConfig; ip != nil {
			// gcloud takes a missing "enabled" for off, as here.
			ipMode = ip.Enabled != nil && *ip.Enabled
			publicClosed = publicClosed || (ip.EnablePublicEndpoint != nil && !*ip.EnablePublicEndpoint)
		}
	}
	switch {
	case !ipMode, publicClosed && dnsOpen:
		return httpsURL(dns), !dnsOpen
	case c.Endpoint == "":
		return "", publicClosed
	}
	return httpsURL(c.Endpoint), publicClosed
}

func httpsURL(host string) string {
	if host == "" {
		return ""
	}
	return "https://" + host
}

// usesDNSEndpoint reports a server named by a host name, not an IP address:
// the entry is to be written with --dns-endpoint.
func usesDNSEndpoint(server string) bool {
	u, err := url.Parse(server)
	return err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil
}

// credentials has get-credentials write cluster's entry into path. A
// credential store gcloud found locked is tried once more, from an empty file.
func (g *gcpCloud) credentials(ctx context.Context, call cloudCaller, cluster CloudCluster, path string) error {
	if !gkeClusterName.MatchString(cluster.Name) {
		return cloudFailure("%q is not a GKE cluster name the wizard passes to gcloud", cluster.Name)
	}
	if needs := needsNewerGcloud(g.gcloudVersion(ctx, call), usesDNSEndpoint(cluster.Server)); needs != "" {
		return cloudFailure("its entry needs gcloud %s or later: update it with %s", needs, g.updateHint())
	}
	args := []string{
		"container", "clusters", "get-credentials", cluster.Name,
		"--location=" + cluster.Region, "--project=" + cluster.Scope, "--account=" + cluster.Identity,
	}
	if usesDNSEndpoint(cluster.Server) {
		args = append(args, "--dns-endpoint")
	}
	c := cloudCall{Args: args, Env: gkeCredentialsEnv, Kubeconfig: path, Kind: cloudCallCredentials}
	_, err := gcloudRetrying(ctx, call, c, func() { _ = os.Remove(path) })
	return err
}

// signIn runs gcloud's browser sign-in of a person's account, without making
// it gcloud's active one. A service account signs in with its key, which the
// wizard does not take.
func (g *gcpCloud) signIn(ctx context.Context, call cloudCaller, identity string) error {
	if gcpIdentityKind(identity) == cloudIdentityService {
		return cloudFailure("a service account signs in with its key: gcloud auth activate-service-account --key-file=…")
	}
	if !gcpAccount.MatchString(identity) {
		return cloudFailure("%q is not an account gcloud signs in", identity)
	}
	// Run once, without the locked-store retry: a second run would open a
	// second browser tab the person did not ask for.
	args := []string{"auth", "login", identity, "--force", "--no-activate", "--brief"}
	res, err := call(ctx, cloudCall{Tool: gcloudTool, Args: args, Kind: cloudCallSignIn})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return classifyGcloud(res.Stderr)
	}
	return nil
}

// defaultIdentity is gcloud's account in the active configuration, the one
// gke-gcloud-auth-plugin uses without --account (CLOUDSDK_CORE_ACCOUNT, when
// call pins it, wins).
func (g *gcpCloud) defaultIdentity(ctx context.Context, call cloudCaller) (string, error) {
	res, err := call(ctx, cloudCall{Tool: gcloudTool, Args: []string{"config", "get-value", "account"}, Kind: cloudCallList})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", classifyGcloud(res.Stderr)
	}
	account := strings.TrimSpace(string(res.Stdout))
	if account == "" {
		return "", cloudFailure("gcloud has no active account: sign in from a terminal with gcloud auth login")
	}
	return account, nil
}

// signInKind: a person's account signs in in the browser, a service account
// with its key, outside VorPilot.
func (g *gcpCloud) signInKind(_ context.Context, _ cloudCaller, identity string) (string, error) {
	if gcpIdentityKind(identity) == cloudIdentityService {
		return cloudSignInService, nil
	}
	return cloudSignInBrowser, nil
}

// principal: a cluster's IAM and RBAC name the account itself.
func (g *gcpCloud) principal(identity string) (arn, kind string) {
	return identity, "account"
}

// pin keeps an entry on its account, and on the gcloud configuration
// directory the wizard's runs used when it is not the default one.
func (g *gcpCloud) pin(cluster CloudCluster, env *envList) cloudPin {
	pin := cloudPin{Args: [][]string{{"--account=" + cluster.Identity}}}
	if dir := env.get("CLOUDSDK_CONFIG"); dir != "" && !samePath(filepath.Clean(dir), defaultGcloudConfigDir(env)) {
		pin.Env = []string{"CLOUDSDK_CONFIG=" + dir}
	}
	return pin
}

// defaultGcloudConfigDir is where gcloud keeps its configuration unless told.
func defaultGcloudConfigDir(env *envList) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(env.get("APPDATA"), "gcloud")
	}
	return filepath.Join(homedir.HomeDir(), ".config", "gcloud")
}

// classifyGcloud tells a failed gcloud run's class from its stderr. gcloud
// prints a refusal two ways: the Kubernetes Engine commands as "ResponseError:
// code=403, message=…", the others (projects list) as "PERMISSION_DENIED: …"
// or "NOT_FOUND: …", with "reason: SERVICE_DISABLED" when the API is off.
func classifyGcloud(stderr string) error {
	lower := strings.ToLower(stderr)
	for _, text := range gcpSignInTexts {
		if strings.Contains(lower, text) {
			return &cloudError{Class: cloudClassSignIn, Message: "the account has to sign in to Google Cloud again"}
		}
	}
	denied := strings.Contains(stderr, "code=403") || strings.Contains(stderr, "PERMISSION_DENIED")
	class := cloudClassFailed
	switch {
	case strings.Contains(stderr, "SERVICE_DISABLED") ||
		(denied && (strings.Contains(stderr, "has not been used") || strings.Contains(stderr, "is disabled"))):
		class = cloudClassAPIDisabled
	case denied:
		class = cloudClassAccessDenied
	case strings.Contains(stderr, "code=404") || strings.Contains(stderr, "NOT_FOUND"):
		class = cloudClassNotFound
	}
	return &cloudError{Class: class, Message: gcloudErrorLine(stderr)}
}

// gcloudErrorLine is the one line of stderr a message quotes: gcloud's ERROR
// line without its command, else the last line; bounded.
func gcloudErrorLine(stderr string) string {
	line := gcloudLine(stderr, "ERROR:")
	if line == "" {
		lines := strings.Split(strings.TrimSpace(stderr), "\n")
		line = strings.TrimSpace(lines[len(lines)-1])
	}
	line = strings.TrimSpace(strings.TrimPrefix(line, "ERROR:"))
	if rest, ok := strings.CutPrefix(line, "(gcloud."); ok {
		if _, after, found := strings.Cut(rest, ") "); found {
			line = after
		}
	}
	if rest, ok := strings.CutPrefix(line, "ResponseError: "); ok {
		if _, message, found := strings.Cut(rest, "message="); found {
			line = message
		}
	}
	return cloudMessageLine(line, "gcloud failed")
}

// gcloudLine is the first line of stderr holding text, without a WARNING
// prefix; "" for none.
func gcloudLine(stderr, text string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, text) {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "WARNING:"))
		}
	}
	return ""
}
