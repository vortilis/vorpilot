// cloud_bindings.go — the Wails bindings of the add-from-cloud wizard
// (Desktop only): the clouds and their tools, identities and scopes, the
// sign-in, the discovery and write jobs and their snapshots, the preview of a
// write, the clusters the person ignores and the connections a sync lists
// clusters through. Job progress also comes as
// events on "cloud:job:<id>" (cloud_job.go). The work is cloud_service.go's.
//
// A refusal reaches the page as "<class>: <sentence>", like the kubeconfig
// editor's ("<code>: <sentence>", which passes as it is): Wails hands the
// page an error's text only, and the page decides by the class, never by the
// sentence.
package backend

import (
	"errors"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// emitEvent sends a Wails event once Wails gave the app its context (before
// that there is no page to listen).
func (b *ScoutBackend) emitEvent(name string, data any) {
	if b.wailsCtx != nil {
		wailsRuntime.EventsEmit(b.wailsCtx, name, data)
	}
}

// StopCloudCommands kills every CLI the wizard runs; the app calls it when it
// quits (a function, not a method: Wails would offer a method to the page).
func StopCloudCommands(b *ScoutBackend) {
	if b != nil && b.cloud != nil {
		b.cloud.stop()
	}
}

// cloudBindingError is err as the page reads it: "<class>: <sentence>".
func cloudBindingError(err error) error {
	if err == nil {
		return nil
	}
	var edit *kubeconfigEditError
	if errors.As(err, &edit) {
		return edit
	}
	class, message := classifyCloudError(err)
	return errors.New(class + ": " + message)
}

// GetCloudTools lists the clouds the wizard knows and whether their tools are found.
func (b *ScoutBackend) GetCloudTools() []CloudProviderInfo {
	return b.cloud.infos()
}

// GetCloudIdentities lists who provider's CLI can act as, with the
// provider's notes on what it does not list.
func (b *ScoutBackend) GetCloudIdentities(provider string) (CloudIdentities, error) {
	identities, err := b.cloud.identities(provider)
	return identities, cloudBindingError(err)
}

// GetCloudScopes lists where identity's clusters can be listed.
func (b *ScoutBackend) GetCloudScopes(provider, identity string) ([]CloudScope, error) {
	scopes, err := b.cloud.scopes(provider, identity)
	return scopes, cloudBindingError(err)
}

// CloudSignIn runs identity's sign-in (it may open the browser) and returns
// when it ends; CancelCloudSignIn ends it early.
func (b *ScoutBackend) CloudSignIn(provider, identity string) error {
	return cloudBindingError(b.cloud.signIn(provider, identity))
}

// CloudSignInContext signs in, through the cloud's CLI, the identity that
// context's exec plugin acts as (cloud_context_signin.go). When the sign-in
// ends it returns every context that acts as the same identity, context
// among them; CancelCloudSignIn ends it early. A context whose plugin is not
// a cloud CLI's (KubeconfigViewExec.CloudSignIn is "") is refused with class
// no-cloud-sign-in.
func (b *ScoutBackend) CloudSignInContext(context string) ([]string, error) {
	served, err := b.cloud.signInContext(context)
	return served, cloudBindingError(err)
}

// CloudSignInState says of the identity context's exec plugin acts as how it
// signs in — "browser" (CloudSignInContext can sign it in), "keys" (an AWS
// profile with keys or a role) or "service" (a Google service account) — and
// whether its cloud session holds now: "valid", "expired" or "unknown".
// Refused like CloudSignInContext for a context whose plugin is not a cloud
// CLI's.
func (b *ScoutBackend) CloudSignInState(context string) (CloudSignInState, error) {
	state, err := b.cloud.signInStateOf(context)
	return state, cloudBindingError(err)
}

// CancelCloudSignIn ends the running sign-in, if any.
func (b *ScoutBackend) CancelCloudSignIn() {
	b.cloud.cancelSignIn()
}

// StartCloudDiscovery starts listing clusters; it returns the job's id.
func (b *ScoutBackend) StartCloudDiscovery(req CloudDiscoveryRequest) (string, error) {
	id, err := b.cloud.startDiscovery(req)
	return id, cloudBindingError(err)
}

// GetActiveCloudJob is the id of the job the page can read ("" for none):
// the page finds its job again after it was left.
func (b *ScoutBackend) GetActiveCloudJob() string {
	return b.cloud.activeJobID()
}

// GetCloudJob is a job's whole state.
func (b *ScoutBackend) GetCloudJob(id string) (CloudJobSnapshot, error) {
	job, err := b.cloud.activeJob(id)
	if err != nil {
		return CloudJobSnapshot{}, cloudBindingError(err)
	}
	return job.snapshot(), nil
}

// CancelCloudJob cancels the units of one identity of a cloud, or the whole
// job when identity is "".
func (b *ScoutBackend) CancelCloudJob(id, provider, identity string) error {
	job, err := b.cloud.activeJob(id)
	if err != nil {
		return cloudBindingError(err)
	}
	job.cancelIdentity(provider, identity)
	return nil
}

// RetryCloudUnits runs a discovery job's failed or cancelled units again.
func (b *ScoutBackend) RetryCloudUnits(id string, units []string) error {
	return cloudBindingError(b.cloud.retry(id, units))
}

// CloseCloudJob ends and forgets a job. Closing a write keeps its
// discovery's clusters; closing the discovery forgets them.
func (b *ScoutBackend) CloseCloudJob(id string) {
	b.cloud.closeJob(id)
}

// PreviewCloudWrite tells what writing the chosen clusters would do.
func (b *ScoutBackend) PreviewCloudWrite(req CloudWriteRequest) (CloudWritePreview, error) {
	preview, err := b.cloud.previewWrite(req)
	return preview, cloudBindingError(err)
}

// WriteCloudClusters starts writing the chosen clusters' entries; it returns
// the job's id (its result says what was written).
func (b *ScoutBackend) WriteCloudClusters(req CloudWriteRequest) (string, error) {
	id, err := b.cloud.startWrite(req)
	return id, cloudBindingError(err)
}

// GetCloudIgnored lists the clusters the person ignores, of every cloud.
func (b *ScoutBackend) GetCloudIgnored() []CloudIgnoredCluster {
	return readCloudIgnored()
}

// IgnoreCloudCluster ignores a cluster: it is still listed, marked, and
// "choose all" leaves it out. The clusters the wizard holds are marked at once.
func (b *ScoutBackend) IgnoreCloudCluster(c CloudIgnoredCluster) error {
	return cloudBindingError(b.cloud.setIgnored(c, true))
}

// UnignoreCloudCluster stops ignoring provider's cluster id.
func (b *ScoutBackend) UnignoreCloudCluster(provider, id string) error {
	return cloudBindingError(b.cloud.setIgnored(CloudIgnoredCluster{Provider: provider, ID: id}, false))
}

// StartCloudSync starts a sync of the entries the wizard wrote and of the
// connections, over every cloud; it returns the job's id. Its snapshot's
// sync field says what it found once it ends.
func (b *ScoutBackend) StartCloudSync() (string, error) {
	id, err := b.cloud.startSync()
	return id, cloudBindingError(err)
}

// PreviewCloudSync tells what writing the chosen part of a sync's finding
// would do, on the files as they are.
func (b *ScoutBackend) PreviewCloudSync(req CloudSyncRequest) (CloudSyncPreview, error) {
	preview, err := b.cloud.previewSync(req)
	return preview, cloudBindingError(err)
}

// WriteCloudSync starts writing the chosen part of a sync's finding as one
// edit; it returns the job's id (its result says what was written and left).
func (b *ScoutBackend) WriteCloudSync(req CloudSyncRequest) (string, error) {
	id, err := b.cloud.startSyncWrite(req)
	return id, cloudBindingError(err)
}

// GetCloudSyncAvailable tells whether a sync has anything to check: an entry
// the wizard wrote in the files, or a connection.
func (b *ScoutBackend) GetCloudSyncAvailable() bool {
	return b.cloud.syncAvailable()
}

// GetCloudConnections lists the connections a sync lists clusters through.
func (b *ScoutBackend) GetCloudConnections() []CloudConnection {
	return readCloudConnections()
}

// SetCloudConnection keeps a connection, in the place of the identity's own.
func (b *ScoutBackend) SetCloudConnection(c CloudConnection) error {
	return cloudBindingError(b.cloud.setConnection(c))
}

// DeleteCloudConnection removes provider's connection of identity.
func (b *ScoutBackend) DeleteCloudConnection(provider, identity string) error {
	return cloudBindingError(deleteCloudConnection(provider, identity))
}
