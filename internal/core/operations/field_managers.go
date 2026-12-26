// field_managers.go — the names VorPilot writes objects under. The API server
// records them as the owners of the fields (metadata.managedFields).
//
// Deploy and the YAML editor share kubectl's name, so an object made with
// `kubectl apply` keeps one owner. Actions of the UI — Scale, Set image,
// Restart, labels, cordon — have their own name: they change a field past the
// file, and a Deploy of a file that says otherwise must say so.
package operations

const (
	// DefaultFieldManager is the owner a manifest is written under.
	DefaultFieldManager = "kubectl-client-side-apply"

	// ActionFieldManager is the owner an action's change is written under. It is
	// always sent: without it the API server takes the name of the process.
	ActionFieldManager = "vorpilot"

	// legacyActionFieldManager is what actions wrote under on a server before
	// ActionFieldManager was sent: the name of its process.
	legacyActionFieldManager = "scout"
)

// resolveFieldManager returns the owner of a manifest's fields.
func resolveFieldManager(requested string) string {
	if requested != "" {
		return requested
	}
	return DefaultFieldManager
}
