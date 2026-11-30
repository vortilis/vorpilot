// init_normal.go — auto-updater constructor.
//
// Factory for the auto-updater. Wired into main.go via:
//
//	updater.NewBinding(updater.NewForApp(updateRepo, version), version)
package updater

// NewForApp constructs the auto-updater for the release repository `repo`, or
// returns nil when `repo` is empty: updates are off unless the build stamps a
// repository (main.updateRepo), which only a distribution's release build does.
func NewForApp(repo, currentVersion string) *Updater {
	if repo == "" {
		return nil
	}
	return NewUpdater(repo, currentVersion)
}
