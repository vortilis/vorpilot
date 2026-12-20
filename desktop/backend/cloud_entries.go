// cloud_entries.go — turns the kubeconfig a cloud's CLI wrote for one cluster
// into the three entries the wizard adds to the user's file.
//
// The CLI writes into a private file (cloudCall.Kubeconfig) a cluster, a user
// and a context under its own names, and sets its current-context. The wizard
// keeps exactly those three, as YAML nodes (key order and the CLI's own
// fields untouched), and:
//   - names all three with the wizard's short name;
//   - pins the identity into the exec plugin (cloudPin): an entry acts as the
//     same profile or account in the app, where the shell's variables are
//     absent, as in a terminal;
//   - marks all three with the vorpilot.io/discovery extension, which tells a
//     later sync which entries are the wizard's (kubectl keeps extensions);
//   - drops current-context.
//
// Then it checks what the entries would do once written. The written
// kubeconfig must keep working with kubectl after VorPilot is uninstalled, so
// an entry runs only its cloud's own plugin, found in the app's PATH or at an
// absolute path outside the app, over a protocol version client-go still
// runs; names no file (certificate-authority,
// client-key, tokenFile) and no path in the app's directories or a temporary
// one; sets no variable of ours; and carries no secret (token, key, password,
// auth-provider) unless the person consented to a cluster that has no other
// way in. Anything else is refused, and the entries are not written.
package backend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	kyaml "sigs.k8s.io/kustomize/kyaml/yaml"
)

// cloudMarkerName is the extension that marks the wizard's entries.
const cloudMarkerName = "vorpilot.io/discovery"

// cloudMarkerVersion is the version of cloudMarker's layout.
const cloudMarkerVersion = 1

// cloudMarker is what the extension holds: where the cluster came from.
type cloudMarker struct {
	Version  int    `json:"version"`
	Provider string `json:"provider"`
	Identity string `json:"identity"`
	Scope    string `json:"scope"`
	Region   string `json:"region"`
	Cluster  string `json:"cluster"` // CloudCluster.ID
}

// cloudEntryKinds are the entry kinds, in the order they are written.
var cloudEntryKinds = []string{kindCluster, kindUser, kindContext}

// cloudEntries is one cluster's three entries, ready to be appended.
type cloudEntries struct {
	name  string
	key   string                 // the cluster's key
	nodes map[string]*kyaml.Node // whole named entries, by kind
	// config is the three entries as client-go reads them.
	config *clientcmdapi.Config
}

// cloudEntryRules is what checkCloudEntries allows.
type cloudEntryRules struct {
	plugins     map[string]bool // exec plugin base names
	allowStatic bool            // a secret in the entry, with the person's consent
	// forbiddenDirs: no value may point into them (the app's, temporary ones).
	forbiddenDirs []string
	lookPath      func(string) (string, error)
}

// prepareCloudEntries takes the one cluster, user and context the CLI wrote
// in data, names them name, pins and marks them, and checks them.
func prepareCloudEntries(data []byte, cluster CloudCluster, name string, pin cloudPin, rules cloudEntryRules) (*cloudEntries, error) {
	doc, err := parseKubeconfigDocument(data)
	if err != nil {
		return nil, cloudFailure("the kubeconfig the CLI wrote is not YAML the wizard can read")
	}
	nodes := map[string]*kyaml.Node{}
	for _, kind := range cloudEntryKinds {
		entry, err := soleEntry(doc, kind)
		if err != nil {
			return nil, err
		}
		setMapString(entry, "name", name)
		nodes[kind] = entry
	}
	body := func(kind string) *kyaml.Node { return mapValue(nodes[kind], kind) }
	setMapString(body(kindContext), "cluster", name)
	setMapString(body(kindContext), "user", name)
	if exec := mapValue(body(kindUser), "exec"); exec != nil && exec.Kind == kyaml.MappingNode {
		applyCloudPin(exec, pin)
	}
	marker := cloudMarker{
		Version: cloudMarkerVersion, Provider: cluster.Provider, Identity: cluster.Identity,
		Scope: cluster.Scope, Region: cluster.Region, Cluster: cluster.ID,
	}
	for _, kind := range cloudEntryKinds {
		setCloudMarker(body(kind), marker)
	}
	config, err := loadCloudEntries(nodes)
	if err != nil {
		return nil, err
	}
	if err := checkCloudEntries(config, name, rules); err != nil {
		return nil, err
	}
	return &cloudEntries{name: name, key: cluster.Key, nodes: nodes, config: config}, nil
}

func cloudFailure(format string, args ...any) error {
	return &cloudError{Class: cloudClassFailed, Message: fmt.Sprintf(format, args...)}
}

// soleEntry is the one entry of kind in doc, with its body a mapping.
func soleEntry(doc *kubeconfigDocument, kind string) (*kyaml.Node, error) {
	list := mapValue(doc.root, kubeconfigListKeys[kind])
	if list == nil || list.Kind != kyaml.SequenceNode || len(list.Content) != 1 {
		return nil, cloudFailure("the CLI did not write exactly one %s", kind)
	}
	entry := list.Content[0]
	if entry.Kind != kyaml.MappingNode {
		return nil, cloudFailure("the CLI wrote a %s the wizard cannot read", kind)
	}
	if body := mapValue(entry, kind); body == nil || body.Kind != kyaml.MappingNode {
		return nil, cloudFailure("the CLI wrote a %s without its settings", kind)
	}
	return entry, nil
}

// applyCloudPin sets pin's variables in exec's env (replacing a same-named
// one) and its flags in exec's args (cloudPin.Args).
func applyCloudPin(exec *kyaml.Node, pin cloudPin) {
	if len(pin.Env) > 0 {
		env := ensureSequence(exec, "env")
		for _, pair := range pin.Env {
			name, value, _ := strings.Cut(pair, "=")
			setNamedValue(env, name, func(item *kyaml.Node) { setMapString(item, "value", value) })
		}
	}
	if len(pin.Args) > 0 {
		args := ensureSequence(exec, "args")
		for _, group := range pin.Args {
			setFlagGroup(args, group)
		}
	}
}

// setFlagGroup puts group ({"--flag=value"} or {"--flag", "value"}) in args
// where the flag stands — "--flag=…", or "--flag" and the value after it —
// or at the end.
func setFlagGroup(args *kyaml.Node, group []string) {
	if len(group) == 0 {
		return
	}
	flag, _, _ := strings.Cut(group[0], "=")
	nodes := make([]*kyaml.Node, 0, len(group))
	for _, arg := range group {
		node := &kyaml.Node{Kind: kyaml.ScalarNode}
		setScalarString(node, arg)
		nodes = append(nodes, node)
	}
	for i, item := range args.Content {
		if item.Kind != kyaml.ScalarNode {
			continue
		}
		end := i + 1
		switch {
		case strings.HasPrefix(item.Value, flag+"="):
		case item.Value == flag:
			end = min(i+2, len(args.Content)) // its value follows
		default:
			continue
		}
		rest := append(nodes, args.Content[end:]...)
		args.Content = append(args.Content[:i], rest...)
		return
	}
	args.Content = append(args.Content, nodes...)
}

// setCloudMarker puts marker into body's extensions, replacing an earlier one.
func setCloudMarker(body *kyaml.Node, marker cloudMarker) {
	value := &kyaml.Node{Kind: kyaml.MappingNode, Tag: kyaml.NodeTagMap}
	setMapValue(value, "version", &kyaml.Node{Kind: kyaml.ScalarNode, Tag: kyaml.NodeTagInt, Value: fmt.Sprint(marker.Version)})
	for _, field := range [][2]string{
		{"provider", marker.Provider}, {"identity", marker.Identity}, {"scope", marker.Scope},
		{"region", marker.Region}, {"cluster", marker.Cluster},
	} {
		setMapString(value, field[0], field[1])
	}
	extensions := ensureSequence(body, "extensions")
	setNamedValue(extensions, cloudMarkerName, func(item *kyaml.Node) { setMapValue(item, "extension", value) })
}

// ensureSequence returns key's value in mapping as a block sequence, making it.
func ensureSequence(mapping *kyaml.Node, key string) *kyaml.Node {
	list := mapValue(mapping, key)
	switch {
	case list == nil:
		list = &kyaml.Node{Kind: kyaml.SequenceNode, Tag: kyaml.NodeTagSeq}
		setMapValue(mapping, key, list)
	case list.Kind != kyaml.SequenceNode:
		resetNode(list, kyaml.SequenceNode, kyaml.NodeTagSeq)
	}
	return list
}

// setNamedValue finds the mapping named name in list (adding it) and lets set fill it.
func setNamedValue(list *kyaml.Node, name string, set func(*kyaml.Node)) {
	for _, item := range list.Content {
		if item.Kind == kyaml.MappingNode {
			if n := mapValue(item, "name"); n != nil && n.Value == name {
				set(item)
				return
			}
		}
	}
	item := &kyaml.Node{Kind: kyaml.MappingNode, Tag: kyaml.NodeTagMap}
	setMapString(item, "name", name)
	set(item)
	list.Content = append(list.Content, item)
}

// loadCloudEntries reads the entries as client-go will once they are in a file.
func loadCloudEntries(nodes map[string]*kyaml.Node) (*clientcmdapi.Config, error) {
	doc, err := parseKubeconfigDocument([]byte(minimalKubeconfig))
	if err != nil {
		return nil, err
	}
	for _, kind := range cloudEntryKinds {
		doc.appendEntry(kind, nodes[kind])
	}
	out, err := doc.bytes()
	if err != nil {
		return nil, cloudFailure("the entries could not be written out")
	}
	config, err := clientcmd.Load(out)
	if err != nil {
		return nil, cloudFailure("the entries the CLI wrote do not load") // client-go's text may quote secrets
	}
	return config, nil
}

// checkCloudEntries refuses entries the wizard must not write (file comment).
func checkCloudEntries(config *clientcmdapi.Config, name string, rules cloudEntryRules) error {
	cluster, user, context := config.Clusters[name], config.AuthInfos[name], config.Contexts[name]
	if cluster == nil || user == nil || context == nil || context.Cluster != name || context.AuthInfo != name {
		return cloudFailure("the entries do not hang together")
	}
	if len(clusterRefusals(cluster)) > 0 || len(userRefusals(user)) > 0 {
		return cloudFailure("client-go would refuse the entries the CLI wrote")
	}
	if cluster.CertificateAuthority != "" || user.ClientCertificate != "" || user.ClientKey != "" || user.TokenFile != "" {
		return cloudFailure("the entries name a file, which would tie them to this machine's state")
	}
	if err := checkCloudPaths([]string{cluster.Server, cluster.ProxyURL}, rules); err != nil {
		return err
	}
	if user.Exec == nil {
		return checkStaticUser(user, rules)
	}
	return checkExecUser(user, rules)
}

// checkExecUser allows a user signing in through the cloud's own plugin only,
// with no secret beside it and nothing of the app in its command, arguments
// and variables.
func checkExecUser(user *clientcmdapi.AuthInfo, rules cloudEntryRules) error {
	if user.Token != "" || user.Password != "" || len(user.ClientKeyData) > 0 || user.AuthProvider != nil {
		return cloudFailure("the entry holds a secret besides its sign-in command")
	}
	if !cloudExecAPIVersions[user.Exec.APIVersion] {
		return cloudFailure("the entry's sign-in command uses %s, which kubectl and VorPilot no longer run: update the cloud's CLI", user.Exec.APIVersion)
	}
	if err := checkCloudCommand(user.Exec.Command, rules); err != nil {
		return err
	}
	values := append([]string{user.Exec.Command}, user.Exec.Args...)
	for _, variable := range user.Exec.Env {
		if strings.HasPrefix(strings.ToUpper(variable.Name), "VORPILOT") {
			return cloudFailure("the entry sets a variable of this app")
		}
		values = append(values, variable.Value)
	}
	return checkCloudPaths(values, rules)
}

// cloudExecAPIVersions are the exec plugin protocols client-go runs: v1alpha1
// went with Kubernetes 1.24, and older AWS CLI version 2 releases still write it.
var cloudExecAPIVersions = map[string]bool{
	"client.authentication.k8s.io/v1beta1": true,
	"client.authentication.k8s.io/v1":      true,
}

// checkStaticUser allows a user without exec only with consent and a secret of its own.
func checkStaticUser(user *clientcmdapi.AuthInfo, rules cloudEntryRules) error {
	if !rules.allowStatic {
		return cloudFailure("the entry holds a secret instead of a sign-in command; it is written only with your consent")
	}
	if user.AuthProvider != nil || (user.Token == "" && len(user.ClientKeyData) == 0) {
		return cloudFailure("the entry has no way to sign in that works without the cloud's CLI")
	}
	return nil
}

// checkCloudCommand allows the cloud's own plugins, found in the app's PATH
// or given by an absolute path outside the app's directories. A plugin the
// app's PATH lacks under its bare name is refused: writing the vendor's
// absolute path in its place is not done.
func checkCloudCommand(command string, rules cloudEntryRules) error {
	base := pluginBase(command)
	if !rules.plugins[base] {
		return cloudFailure("the entry runs %q, which is not this cloud's sign-in command", base)
	}
	if filepath.IsAbs(command) {
		return checkCloudPaths([]string{command}, rules)
	}
	if _, err := rules.lookPath(command); err != nil {
		return cloudFailure("%s is not found in the app's PATH, so the entry would not work in the app", base)
	}
	return nil
}

// cloudNoticeVersionedPath: an entry runs its plugin by a path with a version
// in it (Homebrew's Caskroom/<package>/<version>/…), which an upgrade removes.
const cloudNoticeVersionedPath = "versioned-path"

// versionDir is a directory named as a version: 550.0.0, v2.15.0, 1.2.3-beta.
var versionDir = regexp.MustCompile(`^v?\d+(\.\d+)+([-+_][0-9A-Za-z.]+)?$`)

// versionedPath reports an absolute command whose directories include a version.
func versionedPath(command string) bool {
	if !filepath.IsAbs(command) {
		return false
	}
	for dir := filepath.Dir(command); ; dir = filepath.Dir(dir) {
		if versionDir.MatchString(filepath.Base(dir)) {
			return true
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

// command is the exec plugin the entries run ("" for none).
func (e *cloudEntries) command() string {
	if user := e.config.AuthInfos[e.name]; user != nil && user.Exec != nil {
		return user.Exec.Command
	}
	return ""
}

// pluginBase is an exec plugin command's name as Scout's classifier
// normalises it (execCmdBase in internal/kubernetes): the base name, lower
// case, without ".exe" — so `aws`, `/usr/local/bin/aws` and `AWS.EXE` are one
// plugin. Repeated here rather than exported from Scout: the wizard is the
// Desktop's own and changes nothing in Scout.
func pluginBase(command string) string {
	return strings.TrimSuffix(strings.ToLower(filepath.Base(command)), ".exe")
}

// checkCloudPaths refuses a value pointing into a forbidden directory.
func checkCloudPaths(values []string, rules cloudEntryRules) error {
	for _, value := range values {
		for _, dir := range rules.forbiddenDirs {
			if dir != "" && pathMentions(value, dir) {
				return cloudFailure("the entry points into a directory of this app or a temporary one")
			}
		}
	}
	return nil
}

// pathMentions reports value naming dir or something inside it, alone or
// after a flag's "="; without regard to case where the file system usually
// has none (macOS, Windows).
func pathMentions(value, dir string) bool {
	fold := func(s string) string { return s }
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		fold = strings.ToLower
	}
	dir = fold(filepath.Clean(dir))
	for _, part := range []string{value, value[strings.IndexByte(value, '=')+1:]} {
		part = fold(filepath.Clean(part))
		if part == dir || strings.HasPrefix(part, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// readCloudMarker reads the wizard's marker from an entry's extensions.
func readCloudMarker(extensions map[string]k8sruntime.Object) (cloudMarker, bool) {
	unknown, ok := extensions[cloudMarkerName].(*k8sruntime.Unknown)
	if !ok || len(unknown.Raw) == 0 {
		return cloudMarker{}, false
	}
	var marker cloudMarker
	if err := json.Unmarshal(unknown.Raw, &marker); err != nil || marker.Cluster == "" {
		return cloudMarker{}, false
	}
	return marker, true
}

// cloudForbiddenDirs are the directories no entry may point into: the app's
// own (executable, settings, backups) and the temporary ones, each also as
// its links resolve (macOS's /var is /private/var).
func cloudForbiddenDirs(jobDir string) []string {
	dirs := []string{jobDir, os.TempDir(), filepath.Dir(appConfigPath()), kubeconfigEdits.dir()}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/tmp") // os.TempDir is the per-user one there
	}
	for _, dir := range dirs {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
			dirs = append(dirs, resolved)
		}
	}
	return dirs
}
