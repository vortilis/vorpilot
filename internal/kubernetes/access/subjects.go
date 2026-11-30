// subjects.go — the subjects of a callers' scope: the group names its
// candidates are looked up by — its groups as the caller credential maps them
// and every authenticated user.
package access

// authenticatedGroup is the group Kubernetes adds to every authenticated
// request, an impersonated one included.
const authenticatedGroup = "system:authenticated"

// subjectsOf is the group names a scope's candidates are looked up by: its
// groups as the caller credential maps them, and every authenticated user.
// nil for Scout's own credential.
func (r *Registry) subjectsOf(identity Identity) []string {
	if r.callers == nil {
		return nil
	}
	return append(r.callers.SubjectGroups(identity.Groups), authenticatedGroup)
}
