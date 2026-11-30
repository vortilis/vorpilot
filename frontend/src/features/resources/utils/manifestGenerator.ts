/**
 * manifestGenerator.ts - Kubernetes manifest generation for "New from Template".
 *
 * Composes multi-document YAML from individual resource templates.
 * Handles DNS-1123 validation and resource ordering.
 */
import { stringifyManifest } from '@/lib/manifestYaml'
import {
  type ManifestGeneratorConfig,
  type WorkloadType,
  type ServiceType,
  generateNamespace,
  generateServiceAccount,
  generateRole,
  generateRoleBinding,
  generatePvc,
  generateDeployment,
  generateStatefulSet,
  generateDaemonSet,
  generateService,
} from './manifestTemplates'

// Re-export types for external consumers
export type { ManifestGeneratorConfig, WorkloadType, ServiceType }

// ═══════════════════════════════════════════════════════════════════════════
// DNS-1123 Validation
// ═══════════════════════════════════════════════════════════════════════════

export function isValidDns1123Name(name: string): boolean {
  if (!name || name.length > 253) return false
  return /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/.test(name)
}

export function getDns1123Error(name: string): string | null {
  if (!name) return 'Name is required'
  if (name.length > 253) return 'Max 253 characters'
  if (!/^[a-z0-9]/.test(name)) return 'Must start with letter or digit'
  if (!/[a-z0-9]$/.test(name)) return 'Must end with letter or digit'
  if (!/^[a-z0-9-]+$/.test(name)) return 'Only lowercase letters, digits, hyphens'
  if (/--/.test(name)) return 'No consecutive hyphens'
  return null
}

// ═══════════════════════════════════════════════════════════════════════════
// Main Generator
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Generate multi-document YAML manifest from config.
 *
 * Resource order:
 * 1. Namespace (if doesn't exist)
 * 2. ServiceAccount (if needed)
 * 3. Role + RoleBinding (if RBAC)
 * 4. PVC (for Deployment/DaemonSet only)
 * 5. Workload (Deployment/StatefulSet/DaemonSet)
 * 6. Service (if enabled)
 */
export function generateManifest(
  config: ManifestGeneratorConfig,
  namespaceExists: boolean
): string {
  const documents: object[] = []

  // 1. Namespace (if doesn't exist)
  if (!namespaceExists && config.namespace) {
    documents.push(generateNamespace(config.namespace))
  }

  // 2. ServiceAccount (if needed)
  if (config.includeServiceAccount || config.includeRbac) {
    documents.push(generateServiceAccount(config))
  }

  // 3. Role + RoleBinding
  if (config.includeRbac) {
    documents.push(generateRole(config))
    documents.push(generateRoleBinding(config))
  }

  // 4. PVC (Deployment/DaemonSet only - StatefulSet uses volumeClaimTemplates)
  if (config.includePvc && config.workloadType !== 'StatefulSet') {
    documents.push(generatePvc(config))
  }

  // 5. Workload
  switch (config.workloadType) {
    case 'Deployment':
      documents.push(generateDeployment(config))
      break
    case 'StatefulSet':
      documents.push(generateStatefulSet(config))
      break
    case 'DaemonSet':
      documents.push(generateDaemonSet(config))
      break
  }

  // 6. Service
  if (config.includeService) {
    documents.push(generateService(config))
  }

  return documents.map((doc) => stringifyManifest(doc)).join('---\n')
}
