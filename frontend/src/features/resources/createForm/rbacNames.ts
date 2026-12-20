/**
 * rbacNames.ts — the names of RBAC objects (Role, ClusterRole, their
 * bindings, a binding's roleRef.name) as the API server checks them: a path
 * segment (ValidatePathSegmentName), not a DNS name — ":" and capitals are
 * fine ("system:aggregate-to-view"), "/" and "%" are not, nor "." or ".." as
 * the whole name. Pure.
 *
 * A "system:" prefix is the Kubernetes components' (bootstrap roles and
 * bindings carry it): allowed, but said.
 */
import { objectName } from './objectNames'
import type { FormDoc } from './formDoc'

/** What is wrong with an RBAC object's name, or null. */
export function rbacNameError(name: string): string | null {
  if (name === '.' || name === '..') return 'May not be "." or ".."'
  if (name.includes('/')) return 'May not contain "/"'
  if (name.includes('%')) return 'May not contain "%"'
  return null
}

/** The check of an RBAC object's own name: required, a path segment. */
export function requiredRbacNameError(doc: FormDoc): string | null {
  const name = objectName(doc).trim()
  return name ? rbacNameError(name) : 'Required'
}

/** A hint about a name that is allowed but reserved by convention, or null. */
export function rbacNameWarning(name: string): string | null {
  return name.trim().startsWith('system:') ? 'Reserved for Kubernetes components' : null
}
