// se_processes_boundary_test.go pins that the open core knows nothing of the
// processes an extension runs beside the main Scout nor of the
// settings it loads for its parts of the main Scout: their roles,
// life cycle and settings are the extension's, and come back only through the generic
// seams (app.RoleRunner, app.AppRoleProvider, the services and runtime config
// keys it registers in Wire, ClusterManager setters). The
// kube-proxy process and its SCOUT_KUBE_ACCESS_* settings moved first, then
// the agent and the tunnel gateway with SCOUT_AGENT_*, SCOUT_GATEWAY_* and
// SCOUT_REMOTE_AGENT_*, then the catalog's, the visibility policy's, leader
// election's and the license's settings; then the feature code that still sat
// in core packages: kubectl access's credential policy, the agent
// health probe, the license-free RPC set, the remote port-forward writer
// metric and its finalize reasons; then the Admins area registry, the OIDC
// guard's settings with the admin decision and the leader-election decision;
// then whom to impersonate and the server access scopes' binding
// indexes and informer identities; then how Scout impersonates its callers;
// then the remote clusters' key format, discovery, enrichment and words
// (TestCore_NamesNoRemoteClusterMechanics over every core source: no key
// prefix, no word agent, no name built on it).
// The test fails if a moved file is re-created, if production code of the
// core names one of their identifiers or settings again, or if a role
// dispatching package names a role or such a setting — in code or in a
// comment.
package boundary

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// removedSEProcessFiles moved to an extension (processes, settings, then
// feature code).
var removedSEProcessFiles = []string{
	"internal/app/app_kubeproxy.go",
	"internal/config/kube_access.go",
	"internal/config/gateway.go",
	"internal/config/agent_enrollment.go",
	"internal/config/agent_runtime.go",
	"internal/config/agent_install.go",
	"internal/config/catalog.go",
	"internal/config/catalog_health.go",
	"internal/config/cluster_visibility.go",
	"internal/config/leadership.go",
	"internal/config/licensing.go",
	// Feature code of the extension.
	"internal/kubernetes/kube_access.go",
	"internal/kubernetes/agent_health_probe.go",
	// The Admins area registry.
	"internal/config/admin_vars.go",
	"internal/config/admin_vars_shown.go",
	"internal/config/admin_vars_extension.go",
	"internal/app/app_admin_vars.go",
	// The OIDC guard's settings.
	"internal/config/oidc.go",
	"internal/config/oidc_verifier.go",
	// The impersonation group prefix; the server access scopes'
	// binding indexes (the extension's access.GrantSource).
	"internal/config/impersonation.go",
	"internal/kubernetes/access/binding_index.go",
	"internal/kubernetes/access/binding_projection.go",
	// How Scout impersonates its callers (the extension's caller credential).
	"internal/kubernetes/impersonate.go",
	"internal/kubernetes/unimpersonated_config.go",
	"internal/kubernetes/testing_impersonator.go",
	// The remote clusters' discovery, access review, enrichment gate and
	// status words, under neutral names now (remote_*, remoteClusterStatus.ts).
	"internal/kubernetes/agent_discovery_resolver.go",
	"internal/kubernetes/agent_access_review.go",
	"internal/core/subscription/agent_enrichment_gate.go",
	"frontend/src/lib/agentStatus.ts",
	// The keep file that held an extension's modules in this go.mod: the
	// extension is a module of its own.
	"tools/sedeps/sedeps.go",
}

// seProcessIdentifiers name an extension's process, its life cycle, its settings or
// feature code that moved to the extension.
var seProcessIdentifiers = []string{
	"ProcessRoleKubeProxy", "IsKubeProxyRole", "RunKubeProxy", "KubeProxy", "KubeProxyDeps", "KubeProxyRole",
	"KubeAccessConfig", "DefaultKubeAccessConfig",
	"ProcessRoleTunnelGateway", "ProcessRoleRemoteAgent", "IsTunnelGatewayRole",
	"GatewayConfig", "GatewayTunnelConfig", "DefaultGatewayConfig",
	"AgentEnrollmentConfig", "DefaultAgentEnrollmentConfig", "AgentRuntimeConfig", "AgentInstallConfig",
	"LoadAgentRuntimeConfigFromEnv", "LoadAgentInstallFile", "errAgentsNotInBuild",
	"LoadAgentEnrollmentConfigFromEnv", "LoadGatewayConfigFromEnv", "ValidateControlCapacity", "ValidateCertificateOverlap",
	"AdminGroupAgents",
	"CatalogConfig", "DefaultCatalogConfig", "LoadCatalogConfigFromEnv", "CatalogAndVisibilityApply",
	"ClusterVisibilityConfig", "DefaultClusterVisibilityConfig", "LoadClusterVisibilityConfigFromEnv",
	"LeadershipConfig", "DefaultLeadershipConfig", "LoadLeadershipConfigFromEnv",
	"LicensingConfig", "DefaultLicensingConfig", "LoadLicensingConfigFromEnv",
	// Kubectl access's credential policy, the agent health probe,
	// the license-free RPC set, the remote PF writer metric and the remote PF
	// finalize reasons.
	"KubeAccessCredential", "KubeAccessUnsupported", "KubeAccessToken", "KubeAccessCertificate", "ErrKubeAccessUnsupportedCredential",
	"KubeAccessCredentialOf", "KubeAccessBaseConfig", "classifyKubeAccessAuthInfo",
	"NewAgentHealthClient", "AgentHealthClient", "AgentHealthObservation",
	"AgentHealthStepReadyz", "AgentHealthStepImpersonateUsers", "AgentHealthStepImpersonateGroups",
	"IsAlwaysAllowed",
	"ObservePortForwardWriterSend", "SetPortForwardWriterHook", "PFWriterSendSeconds",
	"FinalizeReasonPendingTimeout", "FinalizeReasonHelperDisconnect", "FinalizeReasonAuthorityDeny",
	"FinalizeReasonTargetFailure", "FinalizeReasonSetupRollback",
	// The Admins area registry.
	"AdminVar", "AdminVarValue", "AdminVarKind", "AdminVarHidden", "AdminVariables", "AdminVariablesProvider",
	"NewAdminVarValue", "CheckAdminVariables", "MergeAdminVariables", "wireGlobalVariables", "SetGlobalVariables",
	"AdminVarDuration", "AdminVarInt", "AdminVarBool", "AdminVarEnum", "AdminVarGroupList", "AdminVarIdentifier",
	"AdminGroupAccessScope", "AdminGroupAccess", "AdminGroupMemory", "AdminGroupLists", "AdminGroupClusters",
	"AdminGroupSessions", "AdminGroupLogs",
	// The OIDC guard's settings, the admin decision and the blocklist.
	"OIDCConfig", "DefaultOIDCConfig", "LoadOIDCConfigFromEnv", "OIDCConfigFor", "validateOIDCVerifierConfig",
	"IsAdminFromContext", "AdminGroupsSet", "BlockedUser",
	// Whether the extension elects a leader is its own decision.
	"ElectLeader", "ElectsLeader", "leaderElectionApplies", "errExtensionMissedLeaderElection",
	// Whom to impersonate and the server access registry are the
	// extension's.
	"ImpersonateGroupPrefix", "DefaultImpersonateGroupPrefix", "loadImpersonateGroupPrefix", "TokenIdentity",
	"SetImpersonationEntitlement", "impersonationEntitlement", "impersonationEntitled", "impersonationGroups",
	"SetTokenIdentity", "bindingIndex", "newBindingIndex", "bindingPool", "poolBindings", "bindingFeed", "bindingChange",
	"projectBindingSubjects", "subjectHold", "resourceRoleBindings", "resourceClusterRoleBindings",
	"errBindingsUnreadable", "problemBindings", "problemAgentBindings",
	"FallbackDisabled", "FallbackRBUnreadable", "FallbackCRBUnreadable",
	// How Scout impersonates its callers: the extension's caller credential.
	"Impersonator", "SetImpersonator", "ContextImpersonator", "applyImpersonation", "impersonationIdentity",
	"impersonatedGroups", "ImpersonationFor", "InformerGroupsHash", "GroupsHashFor", "RestConfigWithoutImpersonation",
	"GetImpersonatedRestConfig", "GetImpersonatedClient", "GetImpersonatedClientWithTimeout",
	"GetImpersonatedClientWithTimeoutAndRequestInfo", "GetImpersonatedClientNoTimeout",
	// The access engine no longer knows the deployment or the extension's
	// review identity: the registry is for callers or of Scout's own
	// credential, and the review backend recognizes its own refusal and users.
	"ModeServer", "ModeDesktop", "impersonationRefused", "problemReviewUser", "reservedUser", "AccessReviewUser",
	// Renamed to neutral names (NewGrantedRegistry, ReviewBackend, GrantSource,
	// CallerScoped, SubjectGroups).
	"NewServerRegistry", "NewServerRegistryForTesting", "NewMutableServerRegistryForTesting", "ServerBackend",
	"ServerSource", "ServerSourceFactory", "CallerImpersonated", "ImpersonatedGroups", "computeServer",
	// The user shared informers read as and its caller-facing rewrite are the
	// grant source's; the informer kinds have neutral names (shared, full).
	"InformerGroupsetUser", "callerFacingMessage", "IdentityCanonical", "IdentityToken",
	// The groups hash an extension keys by and the admin decision recorded with
	// sessions are the extension's.
	"ComputeGroupsHash", "SetAdminResolver",
	// The remote clusters' key format and the agent's provider are the
	// extension's: the core asks the remote provider which keys it owns, and its
	// streams know only that a credential may rotate.
	"AgentClusterKeyPrefix", "IsAgentClusterKey", "IsAgentCluster", "classifyAgentAuthFailure", "agentAuthCause",
	"SetAgentCluster", "AgentCluster", "agentCluster", "ProviderAgent", "ProviderDirect", "AgentShaped",
	// Discovery of remote clusters is neutral: the installed cache, this
	// replica's resolver and their timing are the remote clusters'.
	"InstallAgentDiscovery", "LookupAgentDiscoveryCache", "RemoveAgentDiscoveryCache", "InvalidateAgentDiscovery",
	"ConfigureAgentDiscovery", "AgentDiscoveryTiming", "AgentDiscoveryMissRefreshInterval", "AgentDiscoveryMaxAge",
	"AgentDiscoveryIdleTTL", "agentDiscoveryResolver", "agentDiscoveryCache", "fetchAgentDiscovery",
	"stopAgentDiscovery", "resolveAgentType", "agentTypeLookups", "agentGVRLookups", "agentScopeLookups",
	"agentKindLookups",
	// Enrichment of remote clusters and the review of their own access
	// identity are neutral too.
	"agentEnrichmentGate", "agentEnrichmentAnswer", "agentEnrichmentFailureShare", "newAgentEnrichmentGate",
	"skipAgentClusterEnrichers", "AgentIdentityCanList",
	// The hub admin's user management and settings are the extension's own
	// service (HubAdminService): the core keeps no handler or refusal for them.
	"GlobalVariablesHandler", "SetGlobalVariablesHandler", "ServeGlobalVariables", "errNoSessionAuthority",
}

// remoteKeyPrefix is the extension's remote cluster key prefix: no string
// literal of the core's production code starts with it, since the core never
// spells a key format.
const remoteKeyPrefix = "rc-"

// settingName is how a comment names a setting.
var settingName = regexp.MustCompile(`SCOUT_[A-Z0-9_]+`)

// seProcessSettings prefix the settings an extension loads itself. The license's own
// settings are the extension's too; the core keeps only the generic switch
// SCOUT_LICENSING_REQUIRED, which no prefix here matches. The OIDC guard's
// settings and impersonation's are the extension's as well.
var seProcessSettings = []string{
	"SCOUT_KUBE_ACCESS_", "SCOUT_AGENT_", "SCOUT_GATEWAY_", "SCOUT_REMOTE_AGENT_",
	"SCOUT_CATALOG_", "SCOUT_CLUSTER_VISIBILITY_", "SCOUT_LEADER_",
	"SCOUT_LICENSE_",
	"SCOUT_OIDC_", "SCOUT_ADMIN_GROUPS", "SCOUT_VIEWER_GROUPS", "SCOUT_SESSION_TTL", "SCOUT_SESSION_BLOCK_",
	"SCOUT_INTROSPECTION_", "SCOUT_IMPERSONATE_GROUP_PREFIX", "SCOUT_INFORMER_IDENTITY",
}

// seProcessRoles are the extension's role names (as string literals), seProcessWords the
// way comments name them (lower case), and roleDispatchers the core packages
// that select process roles. Elsewhere such a word may mean something else
// (kube-proxy is also a Kubernetes component).
var (
	seProcessRoles  = []string{`"kube-proxy"`, `"tunnel-gateway"`, `"remote-agent"`}
	seProcessWords  = []string{"kube-proxy", "kubeproxy", "tunnel-gateway", "tunnel gateway", "remote-agent"}
	roleDispatchers = []string{"cmd/", "internal/app/", "internal/config/"}
)

// namesSESetting reports the first extension settings prefix a string literal names,
// or "".
func namesSESetting(literal string) string {
	for _, prefix := range seProcessSettings {
		if strings.Contains(literal, prefix) {
			return prefix
		}
	}
	return ""
}

func TestSEProcesses_NotInTheCore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range removedSEProcessFiles {
		if _, err := os.Stat(filepath.Join(root, path)); err == nil {
			t.Errorf("%s exists in the core — the process belongs to an extension", path)
		}
	}

	var naming []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			// WalkDir does not follow the overlay symlink (internal/enterprise).
			if name := entry.Name(); name == "vendor" || name == "gen" || name == "node_modules" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		dispatcher := slices.ContainsFunc(roleDispatchers, func(prefix string) bool { return strings.HasPrefix(rel, prefix) })
		if dispatcher {
			for _, group := range file.Comments {
				text := group.Text()
				for _, word := range seProcessWords {
					if strings.Contains(strings.ToLower(text), word) {
						naming = append(naming, rel+": a comment names "+word)
					}
				}
				for _, name := range settingName.FindAllString(text, -1) {
					if prefix := namesSESetting(name); prefix != "" {
						naming = append(naming, rel+": a comment names "+name)
					}
				}
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.Ident:
				if slices.Contains(seProcessIdentifiers, n.Name) {
					naming = append(naming, rel+": "+n.Name)
				}
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					return true
				}
				if prefix := namesSESetting(n.Value); prefix != "" {
					naming = append(naming, rel+": reads "+prefix+"*")
				}
				// Unquoted, so a raw string or an escape spells it too.
				if value, err := strconv.Unquote(n.Value); err == nil && strings.HasPrefix(value, remoteKeyPrefix) {
					naming = append(naming, rel+": spells the remote key format "+n.Value)
				}
				if dispatcher && slices.Contains(seProcessRoles, n.Value) {
					naming = append(naming, rel+": names the role "+n.Value)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(naming) > 0 {
		t.Errorf("core code naming an extension's processes or features: %v — they belong to the extension (app.RoleRunner, the extension seams)", naming)
	}
}

// TestCore_NamesNoExtensionOrItsSettings: the core's production
// code — Go, proto and the frontend, comments included — never names the
// extension ("VorPilot Server") nor a setting it loads itself; it speaks of
// "an extension" and its seams. Tests, generated code, build output and docs
// are not read (walkCoreSources).
func TestCore_NamesNoExtensionOrItsSettings(t *testing.T) {
	var naming []string
	walkCoreSources(t, func(rel, content string) {
		if strings.Contains(strings.ReplaceAll(content, "VorPilot Server CE", ""), "VorPilot Server") {
			naming = append(naming, rel+": VorPilot Server")
		}
		for _, name := range settingName.FindAllString(content, -1) {
			if prefix := namesSESetting(name); prefix != "" {
				naming = append(naming, rel+": "+name)
			}
		}
	})
	if len(naming) > 0 {
		t.Errorf("core files naming the extension or its settings: %v", naming)
	}
}

// walkCoreSources calls visit with every production source file of the core
// — Go, proto, the frontend (TS, Vue, HTML, CSS, JSON, JS) and Makefiles —
// relative to the repository root, with its content. Tests, generated code
// (gen, the Wails bindings), build output, coverage, docs, vendored code, the
// overlay and every symlink are left out: a link is never the core's file, the
// overlay links an extension's tree and its maintainers' instructions in.
func walkCoreSources(t *testing.T, visit func(rel, content string)) {
	t.Helper()
	walkCore(t, false, visit)
}

// walkCoreSourcesAndTests is walkCoreSources plus the core's tests — Go test
// files, the frontend's __tests__, *.test.* and *.spec.* files and its test
// helpers (frontend/src/test) — which ship with the open core as its code does.
// This package is left out: its tests name what they keep out of the core.
// Test data (testdata) is not read.
func walkCoreSourcesAndTests(t *testing.T, visit func(rel, content string)) {
	t.Helper()
	walkCore(t, true, visit)
}

func walkCore(t *testing.T, withTests bool, visit func(rel, content string)) {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	skipped := []string{
		filepath.Join(root, "frontend", "src", "enterprise"), // the overlay
		filepath.Join(root, "frontend", "wailsjs"),           // generated Wails bindings
		filepath.Join(root, "frontend", "coverage"),          // test output
	}
	if withTests {
		skipped = append(skipped, filepath.Join(root, "internal", "boundary"))
	}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			testDir := name == "__tests__" || name == "test"
			if slices.Contains(skipped, path) || name == "node_modules" || strings.HasPrefix(name, "dist") || name == "gen" ||
				(testDir && !withTests) || name == "testdata" || name == "docs" || name == "vendor" ||
				(strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		base := filepath.Base(path)
		scanned := slices.Contains(vorpfScanned, filepath.Ext(path)) || slices.Contains([]string{".js", ".mjs"}, filepath.Ext(path)) ||
			base == "Makefile"
		testFile := strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
		if (testFile && !withTests) || !scanned {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		visit(filepath.ToSlash(rel), string(content))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var (
	// remoteKeyText is the extension's remote cluster key prefix as text:
	// the core spells no key format, in code or in comments.
	remoteKeyText = regexp.MustCompile(`\brc-`)
	// agentName is the extension's name for its remote clusters' connector, or
	// any name built on it wherever the word stands (agent, isAgentKey, isAgent,
	// viaAgents, agentless, agent_cluster).
	agentName = regexp.MustCompile(`\b\w*[Aa]gent\w*`)
	// agentConstant is an upper-case one (AGENT_HEALTH_REASONS, IS_AGENT).
	agentConstant = regexp.MustCompile(`\b[A-Z0-9_]*AGENT[A-Z0-9_]*\b`)
	// notTheWord is text that only looks like it: the HTTP header and the
	// browser property, and the color.
	notTheWord = regexp.MustCompile(`(?i:user[-_]?agent)|(?i:magenta)`)
)

// remoteMechanicsAllowed are the exceptions to TestCore_NamesNoRemoteClusterMechanics,
// file → phrases allowed there (a legitimate text such as a third-party
// agent's name), cut from the file before it is searched. The free core's
// test that it serves none of an extension's services names one of them.
var remoteMechanicsAllowed = map[string][]string{
	"internal/app/extension_test.go": {"scout.v1.AgentEnrollmentAdminService"},
	// AKS names a node's pool in these labels (the upgrade check reads them).
	"internal/core/upgrade/platform.go": {`"kubernetes.azure.com/agentpool"`, `"agentpool"`},
	"internal/core/nodeprice/pool.go":   {`"kubernetes.azure.com/agentpool"`, `"agentpool"`},
	// EKS add-ons and images AWS names with the word (the upgrade check
	// recognizes them).
	"internal/core/upgrade/components.go": {
		"eks-pod-identity-agent", "aws-guardduty-agent", "Amazon GuardDuty agent",
		"eks-node-monitoring-agent", "EKS node monitoring agent",
		"openpolicyagent/gatekeeper", // Gatekeeper's image
	},
	"internal/core/upgrade/components_test.go": {"aws-guardduty-agent", "aws-network-policy-agent", "openpolicyagent/gatekeeper"},
	// Gatekeeper's project page.
	"internal/core/upgrade/componentdata.go": {"open-policy-agent/gatekeeper"},
}

// remoteMechanicsMatches returns what a core source file of extension ext
// says of an extension's remote cluster mechanics: its key prefix anywhere,
// and the word agent or any name built on it (camelCase, snake_case or upper
// case) in Go, proto and the frontend. allowed phrases are cut out first.
func remoteMechanicsMatches(ext, content string, allowed []string) []string {
	text := content
	for _, phrase := range allowed {
		text = strings.ReplaceAll(text, phrase, "")
	}
	text = notTheWord.ReplaceAllString(text, "")
	matches := remoteKeyText.FindAllString(text, -1)
	switch ext {
	case ".go", ".proto", ".ts", ".vue":
		matches = append(matches, agentName.FindAllString(text, -1)...)
		matches = append(matches, agentConstant.FindAllString(text, -1)...)
	}
	return matches
}

// TestRemoteMechanicsMatches_Detects pins the detector itself: what it must
// catch and what it must leave alone.
func TestRemoteMechanicsMatches_Detects(t *testing.T) {
	for _, tc := range []struct{ ext, text string }{
		{".ts", "isAgentCluster(c)"},
		{".ts", "const AGENT_HEALTH_REASONS = []"},
		{".ts", "const key = `rc-${id}`"},
		{".vue", "<!-- the agent's tunnel -->"},
		{".go", "// an agent cluster"},
		{".go", "func isAgentKey(id string) bool"},
		{".go", "agentKeys bool"},
		{".go", "type AgentHealth struct{}"},
		{".go", "Cluster string `json:\"agent_cluster\"`"},
		{".go", "const AGENT_LIMIT = 3"},
		{".ts", "if (isAgent(c))"},
		{".ts", "hasAgent && viaAgents"},
		{".vue", "<span v-if=\"agentless\">"},
		{".proto", "// key rc-<uuid>"},
		{".proto", "bool agent_connected = 4;"},
		// The proto names the core had before they became neutral.
		{".proto", "CLUSTER_PROVIDER_AGENT = 2;"},
		{".ts", "provider === 'CLUSTER_PROVIDER_AGENT'"},
		{".go", "replicas *scoutv1.AgentTunnelReplicas"},
		{".css", "/* rc-chip */"},
	} {
		if len(remoteMechanicsMatches(tc.ext, tc.text, nil)) == 0 {
			t.Errorf("%s %q: not caught", tc.ext, tc.text)
		}
	}
	for _, tc := range []struct{ ext, text string }{
		{".ts", "navigator.userAgent"},
		{".go", `req.Header.Set("User-Agent", ua)`},
		{".ts", "provider === 'CLUSTER_PROVIDER_REMOTE'"},
		{".go", "replicas *scoutv1.TunnelReplicas"},
		{".ts", "const accent = 'magenta'"},
		{".go", "brightMagenta, Magenta"},
		{".sh", "src-$i"},
		{".css", "/* the agent column */"},
	} {
		if got := remoteMechanicsMatches(tc.ext, tc.text, nil); len(got) != 0 {
			t.Errorf("%s %q: caught %v", tc.ext, tc.text, got)
		}
	}
	if got := remoteMechanicsMatches(".ts", "the datadog-agent sidecar", []string{"datadog-agent"}); len(got) != 0 {
		t.Errorf("an allowed phrase was caught: %v", got)
	}
	if got := remoteMechanicsMatches(".ts", "datadog-agent and an agent", []string{"datadog-agent"}); len(got) != 1 {
		t.Errorf("an allowed phrase must not allow the word elsewhere: %v", got)
	}
}

// TestCore_NamesNoRemoteClusterMechanics: the core's code and its tests — Go,
// proto, Desktop and the frontend, comments included — speak of remote
// clusters an extension serves, never of its agents, their key format or
// names built on them (remoteMechanicsMatches) — its proto names included
// (CLUSTER_PROVIDER_REMOTE, TunnelReplicas); generated code is not read.
func TestCore_NamesNoRemoteClusterMechanics(t *testing.T) {
	var naming []string
	walkCoreSourcesAndTests(t, func(rel, content string) {
		for _, match := range remoteMechanicsMatches(filepath.Ext(rel), content, remoteMechanicsAllowed[rel]) {
			naming = append(naming, rel+": "+match)
		}
	})
	if len(naming) > 0 {
		t.Errorf("core files naming an extension's remote cluster mechanics: %v — speak of remote clusters; "+
			"the words are the extension's (frontend extensions RemoteClusters)", naming)
	}
}
