// extension_protocols_test.go pins the protocols only an extension speaks out
// of the core: the agent protocols (scout.agent.v1: enrollment and the agent
// tunnel), the private hub protocols (scout.control.v1 files, proto package
// scout.internal.v1: the tunnel dial, the remote cluster registry and the
// port-forward authority), and the scout.v1 services of licensing, agent
// enrollment, kubectl access through the hub, cluster visibility, the hub
// admin's user management and settings, and the caller's session (with the
// messages they carry). The
// extension declares and generates them in its own tree with the same proto
// packages and file paths, so nothing changes on the wire; the core neither
// declares them (api/proto), nor carries their generated Go (gen/go) or
// TypeScript (frontend/src/gen), nor declares their proto packages in a file
// of another name. The core's own SessionService keeps AttachPortForward and
// the remote port-forward fields: that contract is the core's.
package boundary

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// extensionProtocolPaths must not exist in the core.
var extensionProtocolPaths = []string{
	"api/proto/scout/agent",
	"api/proto/scout/control",
	"gen/go/scout/agent",
	"gen/go/scout/control",
}

// extensionScoutV1 are the scout.v1 files an extension declares.
var extensionScoutV1 = []string{"license", "agent_enrollment", "kube_access", "cluster_visibility", "hub_admin", "hub_session"}

// extensionProtoPackage matches the proto packages only an extension declares,
// versioned or not.
var extensionProtoPackage = regexp.MustCompile(`(?m)^package\s+scout\.(agent|internal)\b`)

// extensionServices are the scout.v1 services an extension declares: a core
// file of another name declaring one would register it twice next to the
// extension's (the process panics at start).
var extensionServices = regexp.MustCompile(
	`(?m)^service\s+(LicenseService|AgentEnrollmentAdminService|KubeAccessService|ClusterVisibilityService|HubAdminService|HubSessionService)\b`)

// extensionDeclarations are the RPCs and messages of the hub admin's service
// and of the caller's session that left core services for the extension's: a
// core file declaring one again in scout.v1 would clash with the extension's
// (the process panics at start), and an RPC would bring the contract back into
// a core service. A declaration starts a line or follows a "{" (a one-line
// service or message body).
var extensionDeclarations = regexp.MustCompile(
	`(?m)(^|\{)\s*(rpc\s+(KickUser|UnblockUser|ListBlockedUsers|ListGlobalVariables|GetSession)\b|` +
		`message\s+(KickUserRequest|KickUserResponse|UnblockUserRequest|UnblockUserResponse|` +
		`ListBlockedUsersRequest|ListBlockedUsersResponse|BlockedUser|ListGlobalVariablesRequest|` +
		`ListGlobalVariablesResponse|GlobalVariable|GetSessionRequest|GetSessionResponse)\b)`)

func TestExtensionProtocols_NotInTheCore(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	paths := append([]string(nil), extensionProtocolPaths...)
	for _, name := range extensionScoutV1 {
		paths = append(paths,
			"api/proto/scout/v1/"+name+".proto",
			"gen/go/scout/v1/"+name+".pb.go",
			"gen/go/scout/v1/"+name+"_grpc.pb.go",
			"frontend/src/gen/scout/v1/"+name+"_pb.ts",
		)
	}
	for _, path := range paths {
		_, err := os.Stat(filepath.Join(root, path))
		switch {
		case err == nil:
			t.Errorf("%s exists in the core — an extension's protocol is declared and generated in the extension's tree", path)
		case !errors.Is(err, fs.ErrNotExist):
			t.Errorf("%s: %v", path, err)
		}
	}

	var declaring []string
	err = filepath.WalkDir(filepath.Join(root, "api", "proto"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".proto") {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if extensionProtoPackage.Match(content) || extensionServices.Match(content) || extensionDeclarations.Match(content) {
			rel, _ := filepath.Rel(root, path)
			declaring = append(declaring, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(declaring) > 0 {
		t.Errorf("core proto files declaring an extension's proto package (scout.agent.*, scout.internal.*), service, RPC or message: %v", declaring)
	}
}

// TestExtensionDeclarations_Detects pins the detector itself: what it must
// catch and what it must leave alone.
func TestExtensionDeclarations_Detects(t *testing.T) {
	for _, text := range []string{
		"  rpc KickUser(KickUserRequest) returns (KickUserResponse);",
		"rpc ListGlobalVariables(ListGlobalVariablesRequest) returns (ListGlobalVariablesResponse);",
		"message BlockedUser {",
		"\tmessage GlobalVariable {}",
		"service MetaService { rpc UnblockUser(UnblockUserRequest) returns (UnblockUserResponse); }",
		"message Outer { message ListBlockedUsersResponse {} }",
		"  rpc GetSession(GetSessionRequest) returns (GetSessionResponse);",
		"message GetSessionResponse {",
	} {
		if !extensionDeclarations.MatchString(text) {
			t.Errorf("%q: not caught", text)
		}
	}
	for _, text := range []string{
		"// KickUser moved to the extension's service.",
		"  rpc GetSessionMetrics(GetSessionMetricsRequest) returns (GetSessionMetricsResponse);",
		"message GlobalVariables {",
		"message BlockedUsersPage {",
		"  rpc KickUsers(KickUsersRequest) returns (KickUsersResponse);",
		"  GlobalVariable variable = 1;",
	} {
		if extensionDeclarations.MatchString(text) {
			t.Errorf("%q: caught", text)
		}
	}
}
