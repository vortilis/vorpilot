// cloud_shellenv.go — the cloud variables of the user's login shell, for the
// add-from-cloud wizard.
//
// An app opened from the Finder, the Dock or a desktop launcher does not get
// what the user's shell startup files set: AWS_PROFILE, AWS_CONFIG_FILE,
// CLOUDSDK_CONFIG, AZURE_CONFIG_DIR. The read of the login shell at the app's
// start (shellenv.go) keeps a fixed list of names; of the AWS keys, only
// whether they are set (their values are secrets). They serve the wizard
// only: the configuration locations go into the wizard's own CLI runs, the
// rest are defaults its steps start from, or notes. They never go into the
// app's environment, so exec plugins that already work keep working exactly
// as before.
//
// When the interactive shell timed out at the start, the wizard waits for its
// late answer or the end of the wait for one; with none, it has what the
// login shell gave, or nothing, and falls back to the app's own environment.
package backend

import "context"

// cloudShellVars are the names read from the shell.
var cloudShellVars = []string{
	"AWS_PROFILE",
	"AWS_REGION",
	"AWS_DEFAULT_REGION",
	"AWS_CONFIG_FILE",
	"AWS_SHARED_CREDENTIALS_FILE",
	"AWS_VAULT",
	"CLOUDSDK_CONFIG",
	"CLOUDSDK_ACTIVE_CONFIG_NAME",
	"AZURE_CONFIG_DIR",
}

// cloudShellPresenceVars are read only for whether the shell sets them: they
// hold secrets, so the result has cloudShellPresent for one that is set, never
// its value.
var cloudShellPresenceVars = []string{"AWS_ACCESS_KEY_ID", "AWS_SESSION_TOKEN"}

// cloudShellPresent stands for the value of a presence-only variable that is set.
const cloudShellPresent = "set"

// cloudLocationVars say where a CLI keeps its configuration. They go into the
// wizard's runs, and into a written entry when not the default, so the entry
// works where the shell's variables are absent (the app itself).
var cloudLocationVars = []string{
	"AWS_CONFIG_FILE",
	"AWS_SHARED_CREDENTIALS_FILE",
	"CLOUDSDK_CONFIG",
	"AZURE_CONFIG_DIR",
}

// cloudShellEnv gives the wizard the shell's cloud variables.
type cloudShellEnv struct {
	// wait returns them once the read at the start is final, or nil when ctx ends first.
	wait func(context.Context) map[string]string
}

func newCloudShellEnv() *cloudShellEnv {
	return &cloudShellEnv{wait: startupShellEnv.cloudVars}
}

// values waits for the read at the start to be final and returns the
// variables found; nil when there are none or ctx ends first. Callers must
// not change the map.
func (s *cloudShellEnv) values(ctx context.Context) map[string]string {
	return s.wait(ctx)
}
