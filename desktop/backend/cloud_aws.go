// cloud_aws.go — the add-from-cloud wizard's AWS provider, over the AWS CLI
// version 2 (aws), which is also the entries' exec plugin.
//
// An identity is a profile (`aws configure list-profiles`); a scope is a
// region. Every call that reaches AWS names its profile with --profile, which,
// unlike AWS_PROFILE, also outranks keys exported in the environment, and —
// the sign-in aside, which needs none — its region with --region: the
// profile's own, us-east-1 for a profile without one (the region the shell
// would use only marks the default scope). A profile's region the account
// has not enabled (an opt-in region) refuses its credentials as if they were
// not valid: the sign-in check and the region list then go to the
// partition's main region, and the check says so. What the
// wizard knows of a profile comes from `aws configure get`, one key per run,
// asked only when it matters: the region and the SSO session always, the SSO
// start URL (the older form) without a session, the source profile without
// either. A profile that signs in with AWS IAM Identity Center (SSO) — itself,
// or a role through its source_profile — signs in in the browser, with
// `aws sso login`, which opens the browser itself; one sign-in serves every
// profile of its session (the identity's sign-in group). Any other profile
// (keys, a role over keys, a credential_process, the console's `aws login`)
// signs in outside VorPilot; an expired aws login says what to run.
//
// Several profiles of one SSO session refreshing its token at once can spoil
// the CLI's token cache, so their first calls (the sign-in check, the region
// list) take turns; the clusters are listed after the check, with a fresh token.
//
// Entries are what `aws eks update-kubeconfig` writes — `aws --region R eks
// get-token --cluster-name N --output json` with env AWS_PROFILE — pinned with
// --profile=P at the end of the arguments (one argument: a profile named like
// a flag stays a value; "eks get-token" stays together, so Scout still knows
// the plugin as one that never prompts), and to the CLI's configuration files
// when the wizard's runs used ones other than the default.
//
// Keys the shell exports without a profile are not used: every entry names a
// profile. The identities say so, with how to give the keys one. A profile
// the wizard cannot read (a name it does not pass to a command) is left out
// with a note, not the whole list.
//
// A cluster that was listed but could not be described keeps the id its ARN
// will have (the account comes from the sign-in check), so describing it
// again replaces its row rather than adding one.
package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/sync/semaphore"
	"k8s.io/client-go/util/homedir"
)

const (
	awsProvider     = "aws"
	awsTool         = "aws"
	awsProcessLimit = cloudProcessLimit
	// awsFallbackRegion is where a profile without a region is asked.
	awsFallbackRegion = "us-east-1"
	// awsSourceDepth bounds a chain of source_profile.
	awsSourceDepth = 4
	awsInstallHint = "Install the AWS CLI version 2: https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html"
)

// eksClusterQuery projects describe-cluster to what the wizard reads; the
// certificate authority lets a sync tell an entry whose CA changed.
const eksClusterQuery = "--query=cluster.{arn:arn,endpoint:endpoint,status:status,version:version," +
	"public:resourcesVpcConfig.endpointPublicAccess,ca:certificateAuthority.data}"

var (
	// awsCLIVersion is how `aws --version` starts: aws-cli/2.31.1 Python/…
	awsCLIVersion = regexp.MustCompile(`aws-cli/(([0-9]+)\.[0-9A-Za-z.]+)`)
	// eksClusterName is EKS's syntax of a cluster name.
	eksClusterName = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,99}$`)
	// awsErrorCode is the code of an AWS API error as the CLI prints it.
	awsErrorCode = regexp.MustCompile(`An error occurred \(([0-9A-Za-z.]+)\)`)
	// awsCallerARN is the partition and account of `sts get-caller-identity`'s Arn.
	awsCallerARN = regexp.MustCompile(`^arn:([a-z-]+):[a-z]+::([0-9]{12}):`)
	// eksClusterARN is an EKS cluster's ARN: partition, region, account, name.
	eksClusterARN = regexp.MustCompile(`^arn:([a-z-]+):eks:([a-z0-9-]+):([0-9]{12}):cluster/(.+)$`)
)

// eksReady are the states in which a cluster has a working endpoint.
var eksReady = map[string]bool{"ACTIVE": true, "UPDATING": true}

// awsSignInTexts are what the CLI says when a profile's SSO sign-in is over.
var awsSignInTexts = []string{
	"error when retrieving token from sso",
	"error loading sso token",
	"the sso session associated with this profile",
	"aws sso login",
}

// awsStage tells what a refusal means by where it came: an invalid token in
// the profile's own region is the profile's, in a chosen one the region's
// (an opt-in region the account has not enabled answers so).
type awsStage int

const (
	awsStageAccount awsStage = iota
	awsStageRegion
)

// awsProfile is what the wizard reads of a profile.
type awsProfile struct {
	name          string
	region        string
	ssoSession    string
	ssoStartURL   string
	sourceProfile string // read only when the profile has no SSO of its own
}

// group is the sign-in group of a profile that signs in with SSO itself; "" otherwise.
func (p awsProfile) group() string {
	switch {
	case p.ssoSession != "":
		return "SSO session " + p.ssoSession
	case p.ssoStartURL != "":
		return "SSO " + p.ssoStartURL
	}
	return ""
}

// awsCloud is the AWS provider. Fields after mu are guarded by it.
type awsCloud struct {
	getenv func(string) string

	mu sync.Mutex
	// known are the profiles as last read, each with its sign-in group.
	known map[string]awsKnownProfile
	// turns let the first calls of one sign-in group run one at a time.
	turns map[string]*semaphore.Weighted
	// accounts are the partition and account of each profile that passed a
	// sign-in check, for the ids of clusters not described.
	accounts map[string]awsAccount
}

// awsAccount is where a profile acts: its partition and account id.
type awsAccount struct {
	partition, id string
	// principal is what EKS maps the caller as (awsPrincipal), and its kind.
	principal, principalKind string
}

// awsKnownProfile is a profile with its sign-in group (through source_profile).
type awsKnownProfile struct {
	awsProfile
	signInGroup string
}

func newAWSCloud() *awsCloud {
	return &awsCloud{
		getenv: os.Getenv, known: map[string]awsKnownProfile{},
		turns: map[string]*semaphore.Weighted{}, accounts: map[string]awsAccount{},
	}
}

func (a *awsCloud) processLimit() int { return awsProcessLimit }

func (a *awsCloud) plugins() []string { return []string{awsTool} }

// info finds the CLI: version 2 is usable, version 1 is found but not ready.
func (a *awsCloud) info(ctx context.Context, call cloudCaller) CloudProviderInfo {
	tool := CloudTool{Name: awsTool, Hint: awsInstallHint}
	res, err := call(ctx, cloudCall{Tool: awsTool, Args: []string{"--version"}, Kind: cloudCallList})
	if err == nil && res.ExitCode == 0 {
		// Version 1 printed it on stderr under Python 2.
		if m := awsCLIVersion.FindStringSubmatch(string(res.Stdout) + "\n" + res.Stderr); m != nil {
			tool.Found, tool.Version = true, m[1]
			if m[2] != "2" {
				tool.Warning = "This is version " + m[2] + " of the AWS CLI; the wizard needs version 2. " + awsInstallHint
			}
		}
	}
	return CloudProviderInfo{
		Provider: awsProvider, Label: "AWS",
		Tools: []CloudTool{tool}, Ready: tool.Found && tool.Warning == "",
	}
}

// awsCall is one run of aws for a profile in a region.
type awsCall struct {
	profile, region string
	stage           awsStage
	kind            cloudCallKind
	kubeconfig      string
	args            []string
}

// awsRun runs c with --profile, --region (the fallback for none) and JSON
// output; a run that exits non-zero is classified by c's stage.
func awsRun(ctx context.Context, call cloudCaller, c awsCall) (cloudResult, error) {
	if c.region == "" {
		c.region = awsFallbackRegion
	}
	args := append(append([]string{}, c.args...), "--profile="+c.profile, "--region="+c.region, "--output=json")
	res, err := call(ctx, cloudCall{Tool: awsTool, Args: args, Kind: c.kind, Kubeconfig: c.kubeconfig})
	if err != nil {
		return res, err
	}
	if res.ExitCode != 0 {
		return res, classifyAWS(res.Stderr, c)
	}
	return res, nil
}

// awsMainRegions are the regions every account of a partition has: where an
// account-stage call goes again when the profile's own region refuses it.
var awsMainRegions = map[string]string{"aws": "us-east-1", "aws-cn": "cn-north-1", "aws-us-gov": "us-gov-west-1"}

// awsAccountRun runs an account-stage call in the profile's region and, when
// that region refuses the profile's credentials — an opt-in region the
// account has not enabled answers so — once more in its partition's main
// region. moved is that region when the second run is the answer, else "".
func awsAccountRun(ctx context.Context, call cloudCaller, c awsCall) (res cloudResult, moved string, err error) {
	res, err = awsRun(ctx, call, c)
	main := awsMainRegions[awsPartition(c.region)]
	if err == nil || !awsCredentialsRefused(res.Stderr) || c.region == "" || main == "" || main == c.region {
		return res, "", err
	}
	again := c
	again.region = main
	res2, err2 := awsRun(ctx, call, again)
	switch {
	case err2 == nil:
		return res2, main, nil
	case awsCredentialsRefused(res2.Stderr):
		// The main region refuses them too: it is the credentials, not the region.
		return res2, "", cloudFailure("AWS did not accept the profile's credentials in %s or %s: the keys are not valid", c.region, main)
	}
	return res2, "", err2
}

// awsMovedNotice says an account-stage call went to the main region because
// the profile's own is not enabled for the account.
const awsNoticeRegionNotEnabled = "region-not-enabled"

func awsMovedNotice(profileRegion, moved string) *cloudNotice {
	return &cloudNotice{Class: awsNoticeRegionNotEnabled, Message: fmt.Sprintf(
		"the profile's region %s is not enabled for the account, so the wizard asks %s; aws commands without --region fail with this profile too", profileRegion, moved)}
}

// awsCredentialsRefused reports stderr of a call whose region did not accept
// the profile's credentials: they are not valid, or the region is not enabled.
func awsCredentialsRefused(stderr string) bool {
	m := awsErrorCode.FindStringSubmatch(stderr)
	if m == nil {
		return false
	}
	switch m[1] {
	case "UnrecognizedClientException", "InvalidClientTokenId", "AuthFailure":
		return true
	}
	return false
}

// awsJSON runs c and decodes what it printed into out.
func awsJSON(ctx context.Context, call cloudCaller, c awsCall, out any) error {
	res, err := awsRun(ctx, call, c)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(res.Stdout, out); err != nil {
		return cloudFailure("aws printed something the wizard cannot read")
	}
	return nil
}

// configGet is a profile's setting key, "" when it has none.
func configGet(ctx context.Context, call cloudCaller, profile, key string) (string, error) {
	args := []string{"configure", "get", key, "--profile=" + profile}
	res, err := call(ctx, cloudCall{Tool: awsTool, Args: args, Kind: cloudCallList})
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", nil // not set (exit 1), or nothing the wizard can read
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// readProfile asks the CLI for what the wizard needs of profile, each key
// only when the ones before leave it open.
func readProfile(ctx context.Context, call cloudCaller, name string) (awsProfile, error) {
	p := awsProfile{name: name}
	var err error
	if p.region, err = configGet(ctx, call, name, "region"); err != nil {
		return p, err
	}
	if !awsRegionID.MatchString(p.region) {
		p.region = ""
	}
	if p.ssoSession, err = configGet(ctx, call, name, "sso_session"); err != nil || p.ssoSession != "" {
		return p, err
	}
	if p.ssoStartURL, err = configGet(ctx, call, name, "sso_start_url"); err != nil || p.ssoStartURL != "" {
		return p, err
	}
	p.sourceProfile, err = configGet(ctx, call, name, "source_profile")
	return p, err
}

// readProfiles reads the named profiles at once (the caller bounds the
// processes). A profile that cannot be read is left out, with a note; a
// cancel ends the read.
func readProfiles(ctx context.Context, call cloudCaller, names []string) ([]awsProfile, []string, error) {
	profiles := make([]awsProfile, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			profiles[i], errs[i] = readProfile(ctx, call, name)
		}()
	}
	wg.Wait()
	read := make([]awsProfile, 0, len(profiles))
	var notes []string
	for i, err := range errs {
		if err == nil {
			read = append(read, profiles[i])
			continue
		}
		if class, _ := classifyCloudError(err); class == cloudClassCancelled {
			return nil, nil, err
		}
		_, message := classifyCloudError(err)
		notes = append(notes, fmt.Sprintf("Profile %s is left out: %s.", names[i], message))
	}
	return read, notes, nil
}

// identities are the CLI's profiles, with the notes on keys it does not use.
func (a *awsCloud) identities(ctx context.Context, call cloudCaller, shell map[string]string) (CloudIdentities, error) {
	res, err := call(ctx, cloudCall{Tool: awsTool, Args: []string{"configure", "list-profiles"}, Kind: cloudCallList})
	if err != nil {
		return CloudIdentities{}, err
	}
	if res.ExitCode != 0 {
		return CloudIdentities{}, classifyAWS(res.Stderr, awsCall{stage: awsStageAccount})
	}
	profiles, unread, err := readProfiles(ctx, call, awsProfileNames(res.Stdout))
	if err != nil {
		return CloudIdentities{}, err
	}
	known := awsKnownProfiles(profiles)
	a.mu.Lock()
	a.known = known
	a.mu.Unlock()
	def := a.shellValue(shell, "AWS_PROFILE")
	if _, ok := known[def]; !ok {
		def = "default"
	}
	notes := append(awsEnvironmentNotes(shell, a.getenv), unread...)
	return CloudIdentities{Identities: awsIdentities(known, def), Notes: notes}, nil
}

// shellValue is name as the user's shell sets it, else as the app's own
// environment does (Windows has no shell to ask; an app started from a
// terminal has the terminal's).
func (a *awsCloud) shellValue(shell map[string]string, name string) string {
	return firstNonEmpty(shell[name], a.getenv(name))
}

// awsProfileNames reads `aws configure list-profiles`: a name per line.
func awsProfileNames(out []byte) []string {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// awsKnownProfiles are profiles by name, each with its sign-in group: its
// own SSO, or that of the profile its source_profile chain ends in.
func awsKnownProfiles(profiles []awsProfile) map[string]awsKnownProfile {
	byName := map[string]awsProfile{}
	for _, p := range profiles {
		byName[p.name] = p
	}
	known := make(map[string]awsKnownProfile, len(profiles))
	for _, p := range profiles {
		group := ""
		if source, ok := awsSignInSource(p.name, byName); ok {
			group = source.group()
		}
		known[p.name] = awsKnownProfile{awsProfile: p, signInGroup: group}
	}
	return known
}

// awsSignInSource follows name's source_profile chain to the profile that
// signs in with SSO; false when it ends elsewhere.
func awsSignInSource(name string, byName map[string]awsProfile) (awsProfile, bool) {
	seen := map[string]bool{}
	for depth := 0; depth <= awsSourceDepth && name != "" && !seen[name]; depth++ {
		seen[name] = true
		p, ok := byName[name]
		if !ok {
			break
		}
		if p.group() != "" {
			return p, true
		}
		name = p.sourceProfile
	}
	return awsProfile{}, false
}

// awsIdentities are the profiles, those signing in with SSO first, each by name.
func awsIdentities(known map[string]awsKnownProfile, def string) []CloudIdentity {
	identities := make([]CloudIdentity, 0, len(known))
	for name, p := range known {
		kind := cloudIdentityService
		if p.signInGroup != "" {
			kind = cloudIdentityUser
		}
		identities = append(identities, CloudIdentity{ID: name, Label: name, SignInGroup: p.signInGroup, Default: name == def, Kind: kind})
	}
	sort.Slice(identities, func(i, j int) bool {
		if identities[i].Kind != identities[j].Kind {
			return identities[i].Kind == cloudIdentityUser
		}
		return identities[i].ID < identities[j].ID
	})
	return identities
}

// awsEnvironmentNotes say that keys the shell or the app's environment holds
// without a profile are not used, and how to give them one.
func awsEnvironmentNotes(shell map[string]string, getenv func(string) string) []string {
	value := func(name string) string { return firstNonEmpty(shell[name], getenv(name)) }
	const unused = "The wizard lists clusters by profile only, and each entry it writes names its profile, so it does not use them."
	switch vault := value("AWS_VAULT"); {
	case vault != "":
		return []string{fmt.Sprintf("Your shell has AWS keys from aws-vault (profile %s). %s To add the clusters they reach, add a profile to ~/.aws/config with credential_process = aws-vault export --format=json %s", vault, unused, vault)}
	case value("AWS_ACCESS_KEY_ID") != "" || value("AWS_SESSION_TOKEN") != "":
		return []string{"Your shell exports AWS keys without a profile. " + unused +
			" To add the clusters they reach, give the keys a profile: save long-lived keys with aws configure --profile <name>;" +
			" for temporary keys, set up where they come from as a profile (aws configure sso, a role, a credential_process)."}
	}
	return nil
}

// profile is name as last read, or read now when the identities were not.
func (a *awsCloud) profile(ctx context.Context, call cloudCaller, name string) (awsKnownProfile, error) {
	a.mu.Lock()
	p, ok := a.known[name]
	a.mu.Unlock()
	if ok {
		return p, nil
	}
	read, err := readProfile(ctx, call, name)
	if err != nil {
		return awsKnownProfile{}, err
	}
	p = awsKnownProfile{awsProfile: read, signInGroup: read.group()}
	a.mu.Lock()
	a.known[name] = p
	a.mu.Unlock()
	return p, nil
}

// turn waits for p's sign-in group's turn (file comment); release gives it back.
func (a *awsCloud) turn(ctx context.Context, p awsKnownProfile) (func(), error) {
	if p.signInGroup == "" {
		return func() {}, nil
	}
	a.mu.Lock()
	turn := a.turns[p.signInGroup]
	if turn == nil {
		turn = semaphore.NewWeighted(1)
		a.turns[p.signInGroup] = turn
	}
	a.mu.Unlock()
	if err := turn.Acquire(ctx, 1); err != nil {
		return nil, errCloudCancelled
	}
	return func() { turn.Release(1) }, nil
}

// checkSignIn asks who the profile is, and keeps its partition and account.
// A profile whose region is not enabled for its account passes with a notice.
func (a *awsCloud) checkSignIn(ctx context.Context, call cloudCaller, identity string) error {
	p, err := a.profile(ctx, call, identity)
	if err != nil {
		return err
	}
	release, err := a.turn(ctx, p)
	if err != nil {
		return err
	}
	defer release()
	res, moved, err := awsAccountRun(ctx, call, awsCall{
		profile: identity, region: p.region, stage: awsStageAccount, kind: cloudCallList,
		args: []string{"sts", "get-caller-identity"},
	})
	if err != nil {
		return err
	}
	var caller struct {
		ARN string `json:"Arn"`
	}
	if json.Unmarshal(res.Stdout, &caller) == nil {
		if m := awsCallerARN.FindStringSubmatch(caller.ARN); m != nil {
			principal, kind := awsPrincipal(caller.ARN)
			a.mu.Lock()
			a.accounts[identity] = awsAccount{partition: m[1], id: m[2], principal: principal, principalKind: kind}
			a.mu.Unlock()
		}
	}
	if moved != "" {
		return awsMovedNotice(p.region, moved)
	}
	return nil
}

// awsAssumedRoleARN is an assumed role's session: partition, account, role name.
var awsAssumedRoleARN = regexp.MustCompile(`^arn:([a-z-]+):sts::([0-9]{12}):assumed-role/([^/]+)/.+$`)

// awsPrincipal is the IAM principal an STS caller ARN stands for, as EKS maps
// it (aws-auth, access entries): an assumed role's session is its role —
// arn:<partition>:iam::<account>:role/<name>, without the role's path (an
// AWS IAM Identity Center role lives under aws-reserved/sso.amazonaws.com/…,
// which aws-auth does not match) and without the session — and a user is
// itself. Kind "role" or "user"; "" for another caller (the account's root).
func awsPrincipal(callerARN string) (arn, kind string) {
	if m := awsAssumedRoleARN.FindStringSubmatch(callerARN); m != nil {
		return fmt.Sprintf("arn:%s:iam::%s:role/%s", m[1], m[2], m[3]), "role"
	}
	if strings.Contains(callerARN, ":user/") {
		return callerARN, "user"
	}
	return "", ""
}

// principal is what EKS maps identity as, from its last sign-in check; "" before one.
func (a *awsCloud) principal(identity string) (arn, kind string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accounts[identity]
	return account.principal, account.principalKind
}

// scopes are the regions enabled for the profile's account, or, when it may
// not list them, the regions of its partition. The region the CLI would use
// for the profile in the shell is the default, if the account has it; the
// list itself is asked in the profile's region, as every call is (in the
// main region when the profile's is not enabled).
func (a *awsCloud) scopes(ctx context.Context, call cloudCaller, identity string, shell map[string]string) ([]CloudScope, error) {
	p, err := a.profile(ctx, call, identity)
	if err != nil {
		return nil, err
	}
	home := firstNonEmpty(a.shellValue(shell, "AWS_REGION"), a.shellValue(shell, "AWS_DEFAULT_REGION"), p.region)
	if !awsRegionID.MatchString(home) {
		home = ""
	}
	release, err := a.turn(ctx, p)
	if err != nil {
		return nil, err
	}
	defer release()
	res, _, err := awsAccountRun(ctx, call, awsCall{
		profile: identity, region: p.region, stage: awsStageAccount, kind: cloudCallScopes,
		args: []string{"ec2", "describe-regions", "--query=Regions[].RegionName"},
	})
	// Only EC2's own refusal means the profile may not list regions; a role
	// that cannot be assumed (AccessDenied) is a failure of the profile.
	if err != nil && strings.Contains(res.Stderr, "(UnauthorizedOperation)") {
		return awsRegionScopes(awsKnownRegions(firstNonEmpty(p.region, awsFallbackRegion)), home), nil
	}
	if err != nil {
		return nil, err
	}
	var regions []string
	if err := json.Unmarshal(res.Stdout, &regions); err != nil {
		return nil, cloudFailure("aws printed a region list the wizard cannot read")
	}
	valid := regions[:0]
	enabled := false
	for _, r := range regions {
		if awsRegionID.MatchString(r) {
			valid = append(valid, r)
			enabled = enabled || r == home
		}
	}
	// The list is the account's enabled regions: a default outside it is one
	// the account has not enabled, neither added nor chosen.
	if !enabled {
		home = ""
	}
	return awsRegionScopes(valid, home), nil
}

// eksCluster is describe-cluster's answer, as projected (eksClusterQuery).
type eksCluster struct {
	ARN      string `json:"arn"`
	Endpoint string `json:"endpoint"`
	Status   string `json:"status"`
	Version  string `json:"version"`
	Public   *bool  `json:"public"`
	CA       string `json:"ca"` // base64, as an entry's certificate-authority-data
}

// clusters lists region's clusters and describes each. A cluster that could
// not be described stays in the list, not ready, and the list is incomplete;
// one gone between the list and its description is left out.
func (a *awsCloud) clusters(ctx context.Context, call cloudCaller, identity, region string) ([]CloudCluster, error) {
	if !awsRegionID.MatchString(region) {
		return nil, cloudFailure("%q is not an AWS region", region)
	}
	var listed struct {
		Clusters []string `json:"clusters"`
	}
	list := awsCall{profile: identity, region: region, stage: awsStageRegion, kind: cloudCallList, args: []string{"eks", "list-clusters"}}
	if err := awsJSON(ctx, call, list, &listed); err != nil {
		return nil, err
	}
	clusters := make([]CloudCluster, len(listed.Clusters))
	errs := make([]error, len(listed.Clusters))
	var wg sync.WaitGroup
	for i, name := range listed.Clusters {
		clusters[i] = CloudCluster{
			Provider: awsProvider, Scope: region, Region: region, Name: name, Account: identity,
			ID: a.clusterID(identity, region, name), NotReady: true,
		}
		if !eksClusterName.MatchString(name) {
			errs[i] = cloudFailure("%q is not an EKS cluster name the wizard passes to aws", name)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			var described eksCluster
			errs[i] = awsJSON(ctx, call, awsCall{
				profile: identity, region: region, stage: awsStageRegion, kind: cloudCallList,
				args: []string{"eks", "describe-cluster", "--name=" + name, eksClusterQuery},
			}, &described)
			if errs[i] == nil {
				clusters[i] = described.cluster(clusters[i])
			}
		}()
	}
	wg.Wait()
	kept, keptErrs := clusters[:0], errs[:0]
	for i := range clusters {
		if class, _ := classifyError(errs[i]); class == cloudClassNotFound {
			continue
		}
		kept, keptErrs = append(kept, clusters[i]), append(keptErrs, errs[i])
	}
	return kept, describeErrors(keptErrs)
}

// clusterID is the id a cluster of identity in region will have once
// described — its ARN, when the profile's account is known — so a description
// that failed and one that succeeds later name the same row.
func (a *awsCloud) clusterID(identity, region, name string) string {
	a.mu.Lock()
	account, ok := a.accounts[identity]
	a.mu.Unlock()
	if !ok {
		return "eks:" + region + ":" + name
	}
	return fmt.Sprintf("arn:%s:eks:%s:%s:cluster/%s", account.partition, region, account.id, name)
}

// cluster is c as the wizard lists it, over the listed placeholder.
func (c eksCluster) cluster(listed CloudCluster) CloudCluster {
	if c.ARN != "" {
		listed.ID = c.ARN
	}
	listed.Server, listed.Version, listed.Status = c.Endpoint, c.Version, c.Status
	listed.PrivateOnly = c.Public != nil && !*c.Public
	listed.NotReady = !eksReady[c.Status] || c.Endpoint == ""
	listed.CA = decodeCA(c.CA)
	return listed
}

// exists asks whether the cluster of the ARN id is still there, in its own
// region, as the profile sees it. The profile must look at the cluster's
// account (as its sign-in check found it) and the region must be scope: a
// profile switched to another account would see no cluster, which says
// nothing of this one.
func (a *awsCloud) exists(ctx context.Context, call cloudCaller, identity, scope, id string) (bool, error) {
	m := eksClusterARN.FindStringSubmatch(id)
	if m == nil || !eksClusterName.MatchString(m[4]) || !awsRegionID.MatchString(m[2]) {
		return false, cloudFailure("%q is not the ARN of an EKS cluster", id)
	}
	a.mu.Lock()
	account, known := a.accounts[identity]
	a.mu.Unlock()
	switch {
	case !known:
		return false, cloudFailure("the profile's account is not known: its sign-in check did not tell it")
	case account.partition != m[1] || account.id != m[3]:
		return false, cloudFailure("the profile now signs in to account %s, not the cluster's %s", account.id, m[3])
	case m[2] != scope:
		return false, cloudFailure("the cluster is in %s, not in %s", m[2], scope)
	}
	_, err := awsRun(ctx, call, awsCall{
		profile: identity, region: m[2], stage: awsStageRegion, kind: cloudCallList,
		args: []string{"eks", "describe-cluster", "--name=" + m[4], "--query=cluster.arn"},
	})
	if class, _ := classifyError(err); class == cloudClassNotFound {
		return false, nil
	}
	return err == nil, err
}

// describeErrors is the error of a region's list from its clusters'
// descriptions: none, a cancel or a sign-in as such (the list is retried
// whole), else incomplete.
func describeErrors(errs []error) error {
	failed, first := 0, ""
	for _, err := range errs {
		if err == nil {
			continue
		}
		class, message := classifyCloudError(err)
		if class == cloudClassCancelled || class == cloudClassSignIn {
			return err
		}
		if failed == 0 {
			first = message
		}
		failed++
	}
	if failed == 0 {
		return nil
	}
	return &cloudError{Class: cloudClassIncomplete, Message: fmt.Sprintf("%d of %d clusters could not be read: %s", failed, len(errs), first)}
}

// credentials has update-kubeconfig write cluster's entry into path.
func (a *awsCloud) credentials(ctx context.Context, call cloudCaller, cluster CloudCluster, path string) error {
	if !eksClusterName.MatchString(cluster.Name) || !awsRegionID.MatchString(cluster.Region) {
		return cloudFailure("%q in %q is not a cluster the wizard passes to aws", cluster.Name, cluster.Region)
	}
	_, err := awsRun(ctx, call, awsCall{
		profile: cluster.Identity, region: cluster.Region, stage: awsStageRegion, kind: cloudCallCredentials,
		kubeconfig: path, args: []string{"eks", "update-kubeconfig", "--name=" + cluster.Name},
	})
	return err
}

// signIn runs the SSO sign-in of the profile, or of the one its
// source_profile chain signs in with. A profile without SSO signs in outside.
func (a *awsCloud) signIn(ctx context.Context, call cloudCaller, identity string) error {
	source, err := signInSource(ctx, call, identity)
	if err != nil {
		return err
	}
	if source == "" {
		return cloudFailure("profile %s does not sign in with AWS IAM Identity Center (SSO): it signs in with keys or a role, outside VorPilot", identity)
	}
	res, err := call(ctx, cloudCall{Tool: awsTool, Args: []string{"sso", "login", "--profile=" + source}, Kind: cloudCallSignIn})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return classifyAWS(res.Stderr, awsCall{stage: awsStageAccount, profile: source})
	}
	return nil
}

// defaultIdentity is the profile the CLI uses without --profile, in the app's
// environment as a plugin runs: its AWS_PROFILE, else "default". Not the
// shell's: an app opened from the Dock or a menu does not have it.
func (a *awsCloud) defaultIdentity(context.Context, cloudCaller) (string, error) {
	return firstNonEmpty(a.getenv("AWS_PROFILE"), "default"), nil
}

// signInKind: a profile that signs in with SSO, itself or through its
// source_profile chain, signs in in the browser; any other signs in with
// keys or a role, outside VorPilot.
func (a *awsCloud) signInKind(ctx context.Context, call cloudCaller, identity string) (string, error) {
	source, err := signInSource(ctx, call, identity)
	switch {
	case err != nil:
		return "", err
	case source == "":
		return cloudSignInKeys, nil
	}
	return cloudSignInBrowser, nil
}

// signInSource is the profile name's SSO sign-in runs as, read afresh; "" for none.
func signInSource(ctx context.Context, call cloudCaller, name string) (string, error) {
	seen := map[string]bool{}
	for depth := 0; depth <= awsSourceDepth && name != "" && !seen[name]; depth++ {
		seen[name] = true
		p, err := readProfile(ctx, call, name)
		if err != nil {
			return "", err
		}
		if p.group() != "" {
			return name, nil
		}
		name = p.sourceProfile
	}
	return "", nil
}

// pin keeps an entry on its profile, and on the CLI's configuration files
// when the wizard's runs used ones other than the default.
func (a *awsCloud) pin(cluster CloudCluster, env *envList) cloudPin {
	pin := cloudPin{Args: [][]string{{"--profile=" + cluster.Identity}}}
	for name, file := range map[string]string{"AWS_CONFIG_FILE": "config", "AWS_SHARED_CREDENTIALS_FILE": "credentials"} {
		value := env.get(name)
		if value != "" && !samePath(filepath.Clean(expandHome(value)), filepath.Join(homedir.HomeDir(), ".aws", file)) {
			pin.Env = append(pin.Env, name+"="+value)
		}
	}
	sort.Strings(pin.Env)
	return pin
}

// expandHome is path with a leading ~ as the home directory, as the CLI reads it.
func expandHome(path string) string {
	if path == "~" {
		return homedir.HomeDir()
	}
	if rest, ok := strings.CutPrefix(path, "~"+string(filepath.Separator)); ok {
		return filepath.Join(homedir.HomeDir(), rest)
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(homedir.HomeDir(), rest)
	}
	return path
}

// classifyAWS tells a failed aws run's class from its stderr and the call:
// its stage, and the profile and region a message names.
func classifyAWS(stderr string, c awsCall) error {
	if err := classifyAWSMessage(stderr, c); err != nil {
		return err
	}
	if m := awsErrorCode.FindStringSubmatch(stderr); m != nil {
		if err := classifyAWSCode(m[1], stderr, c); err != nil {
			return err
		}
	}
	return cloudFailure("%s", awsErrorLine(stderr))
}

// classifyAWSMessage tells the failures the CLI itself words (a sign-in that
// is over, a prompt, a profile without credentials); nil for others.
func classifyAWSMessage(stderr string, c awsCall) error {
	// A profile of `aws login` (the console sign-in) signs in again only in a
	// terminal: the wizard runs no aws login, so it says the command.
	if strings.Contains(stderr, "reauthenticate using 'aws login'") {
		return &cloudError{Class: cloudClassSignIn, Message: fmt.Sprintf("the profile's aws login session is over: sign in again in a terminal with aws login --profile %s", firstNonEmpty(c.profile, "<profile>"))}
	}
	lower := strings.ToLower(stderr)
	for _, text := range awsSignInTexts {
		if strings.Contains(lower, text) {
			return &cloudError{Class: cloudClassSignIn, Message: "the profile has to sign in to AWS again"}
		}
	}
	switch {
	case strings.Contains(stderr, "Enter MFA code"):
		return cloudFailure("the profile asks for an MFA code, which the wizard cannot enter: run an aws command with the profile in a terminal, then try again")
	case strings.Contains(stderr, "Unable to locate credentials"):
		return cloudFailure("the profile has no credentials: give it keys (aws configure --profile …) or a credential_process")
	case strings.Contains(stderr, "config profile") && strings.Contains(stderr, "could not be found"):
		return &cloudError{Class: cloudClassNoIdentity, Message: "the profile is not in the AWS CLI's configuration"}
	}
	return nil
}

// classifyAWSCode tells an AWS API error by its code; nil for a code with no
// class of its own.
func classifyAWSCode(code, stderr string, c awsCall) error {
	switch code {
	case "ExpiredToken", "ExpiredTokenException":
		return &cloudError{Class: cloudClassSignIn, Message: "the profile's credentials have expired"}
	case "UnrecognizedClientException", "InvalidClientTokenId", "AuthFailure":
		switch {
		case c.stage == awsStageRegion:
			return &cloudError{Class: cloudClassAPIDisabled, Message: "the region is not enabled for the account"}
		case c.region != "" && awsMainRegions[awsPartition(c.region)] != c.region:
			return cloudFailure("AWS did not accept the profile's credentials in %s: the region is not enabled for the account, or the keys are not valid", c.region)
		}
		// Every account has its partition's main region: the keys it is.
		return cloudFailure("the profile's keys are not valid")
	case "AccessDenied", "AccessDeniedException", "UnauthorizedOperation":
		return &cloudError{Class: cloudClassAccessDenied, Message: awsErrorLine(stderr)}
	case "ResourceNotFoundException":
		return &cloudError{Class: cloudClassNotFound, Message: awsErrorLine(stderr)}
	}
	return nil
}

// awsErrorLine is the one line of stderr a message quotes: the service's
// message of an API error, else the last line; bounded.
func awsErrorLine(stderr string) string {
	line := ""
	for _, l := range strings.Split(stderr, "\n") {
		if strings.Contains(l, "An error occurred (") {
			line = l
			if _, message, ok := strings.Cut(l, " operation: "); ok {
				line = message
			}
			break
		}
	}
	if line == "" {
		lines := strings.Split(strings.TrimSpace(stderr), "\n")
		line = lines[len(lines)-1]
	}
	return cloudMessageLine(line, "aws failed")
}
