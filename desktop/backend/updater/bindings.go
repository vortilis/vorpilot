// bindings.go — thin Wails-binding wrapper around *Updater.
//
// Exists so the Wails runtime can bind a stable `Updater` namespace in
// the frontend (window.go.backend.Updater.*) without exposing all of
// *Updater's internals (http.Client, signing keys, etc).
//
// Methods here:
//   - Enabled()          → whether this build updates itself at all
//   - Check()            → check for an update, return info or nil
//   - Install()          → download + apply the update; frontend should
//     prompt user to restart on success
//   - CurrentVersion()   → what's running
//   - IsUpdateInProgress → frontend state hint to disable the button
//
// A build without an update repository (the default: a plain build of the
// open source) has no updater. The binding then reports Enabled() == false
// and the frontend never checks; only a distribution's release build stamps
// the repository and turns updates on.
package updater

import (
	"context"
	"errors"
	"log"
	"sync/atomic"
)

// Binding is the Wails-exposed facade. One instance per app; wired in
// main.go via options.App.Bind.
type Binding struct {
	updater    *Updater
	version    string
	inProgress atomic.Bool
}

// NewBinding wraps `u` for Wails. A nil updater means updates are off in
// this build (see NewForApp); every method handles it.
func NewBinding(u *Updater, currentVersion string) *Binding {
	return &Binding{updater: u, version: currentVersion}
}

// Enabled reports whether this build updates itself. The frontend asks once
// at startup and, when false, neither checks nor shows any update control.
func (b *Binding) Enabled() bool {
	return b.updater != nil
}

// CheckUpdateResult wraps (*ReleaseInfo, error) into a single JSON-friendly
// response. The frontend checks `HasUpdate` first; when false, `Error`
// describes why (empty on the normal up-to-date case).
type CheckUpdateResult struct {
	HasUpdate bool         `json:"hasUpdate"`
	Release   *ReleaseInfo `json:"release,omitempty"`
	Error     string       `json:"error,omitempty"`
}

// Check returns the newest available release or an up-to-date signal.
// Safe to call concurrently; doesn't mutate state.
//
// No context parameter: Wails would render it as `context.Context` in the
// generated TS binding, forcing frontend callers to construct one. The
// underlying http.Client has a 30s timeout which is the only cancellation
// axis that matters here — nothing to cancel from JS.
func (b *Binding) Check() CheckUpdateResult {
	if b.updater == nil {
		return CheckUpdateResult{Error: "update not available in this build"}
	}
	rel, err := b.updater.CheckForUpdate(context.Background())
	switch {
	case err == nil:
		return CheckUpdateResult{HasUpdate: true, Release: rel}
	case errors.Is(err, ErrUpToDate):
		return CheckUpdateResult{HasUpdate: false}
	default:
		return CheckUpdateResult{Error: err.Error()}
	}
}

// InstallResult wraps Install()'s outcome into a JSON struct. The
// frontend dispatches on `Success`; `Error` is set on any failure.
type InstallResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// Install downloads and applies the newest available update.
// Serialized — concurrent calls return an in-progress error immediately.
// On success the app must be restarted; the frontend is responsible
// for prompting the user.
//
// Like Check(), no ctx parameter exposed to the frontend (see rationale
// on Check). If we ever need user-initiated cancellation mid-download,
// add a separate Binding.Cancel() that toggles an internal cancellable
// context — keeping the ctx out of the public method signature.
func (b *Binding) Install() InstallResult {
	log.Printf("updater/binding: Install() invoked")
	if b.updater == nil {
		log.Printf("updater/binding: Install() — update not available in this build")
		return InstallResult{Error: "update not available in this build"}
	}
	if !b.inProgress.CompareAndSwap(false, true) {
		log.Printf("updater/binding: Install() — already in progress")
		return InstallResult{Error: "update already in progress"}
	}
	defer b.inProgress.Store(false)

	if err := b.updater.DownloadAndApply(context.Background()); err != nil {
		log.Printf("updater/binding: Install() returning error: %v", err)
		return InstallResult{Error: err.Error()}
	}
	log.Printf("updater/binding: Install() success")
	return InstallResult{Success: true}
}

// CurrentVersion returns the build version this binary is running.
func (b *Binding) CurrentVersion() string {
	if b.updater == nil {
		return b.version
	}
	return b.updater.CurrentVersion()
}

// IsUpdateInProgress mirrors the internal mutex. Frontend uses this
// (via a periodic poll or a follow-up "is it done" check) to render the
// "Updating…" state without holding an open Install call.
func (b *Binding) IsUpdateInProgress() bool {
	return b.inProgress.Load()
}
