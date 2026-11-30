/**
 * Protected Namespaces — system namespaces that cannot be suspended
 *
 * Hard block, no override. Suspending these namespaces
 * can leave the cluster inoperable.
 */

const PROTECTED_NAMESPACES = [
  'kube-system',
  'kube-public',
  'kube-node-lease',
] as const

const PROTECTED_PREFIXES = [
  'kube-',
  'openshift-',
  'gke-',
  'aws-',
  'azure-',
  'cattle-',
  'fleet-',
] as const

/**
 * Check if namespace is protected from suspend operations.
 *
 * @param name - Namespace name to check
 * @returns true if namespace is protected (cannot be suspended)
 */
export function isProtectedNamespace(name: string): boolean {
  // Exact match
  if ((PROTECTED_NAMESPACES as readonly string[]).includes(name)) {
    return true
  }

  // Prefix match
  for (const prefix of PROTECTED_PREFIXES) {
    if (name.startsWith(prefix)) {
      return true
    }
  }

  return false
}

/**
 * Get human-readable reason why namespace is protected.
 *
 * @param name - Namespace name
 * @returns Protection reason or undefined if not protected
 */
export function getProtectionReason(name: string): string | undefined {
  // Check exact matches first
  if (name === 'kube-system') {
    return 'kube-system contains critical cluster components (DNS, networking, etc.)'
  }
  if (name === 'kube-public') {
    return 'kube-public contains cluster-wide public resources'
  }
  if (name === 'kube-node-lease') {
    return 'kube-node-lease is required for node heartbeats'
  }

  // Check prefixes
  if (name.startsWith('kube-')) {
    return `"${name}" is a Kubernetes system namespace`
  }
  if (name.startsWith('openshift-')) {
    return `"${name}" is an OpenShift system namespace`
  }
  if (name.startsWith('gke-')) {
    return `"${name}" is a GKE system namespace`
  }
  if (name.startsWith('aws-')) {
    return `"${name}" is an AWS/EKS system namespace`
  }
  if (name.startsWith('azure-')) {
    return `"${name}" is an Azure/AKS system namespace`
  }
  if (name.startsWith('cattle-')) {
    return `"${name}" is a Rancher system namespace`
  }
  if (name.startsWith('fleet-')) {
    return `"${name}" is a Fleet/Rancher system namespace`
  }

  return undefined
}
