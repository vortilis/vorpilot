/**
 * Command Parser Service
 *
 * Parses k9s-style commands and provides autocomplete suggestions.
 *
 * Command types:
 * - Resource navigation: :pod, :deploy, :svc → Navigate to resource type
 * - Namespace switch: :ns <name> → Switch to namespace
 * - Context switch: :ctx <name> → Switch to cluster
 * - Help: :help, :? → Show help
 * - Quit: :q → (placeholder, desktop only)
 *
 * Aliases follow kubectl conventions:
 * - po = pods
 * - deploy = deployments
 * - svc = services
 * - cm = configmaps
 * - etc.
 */

import { RESOURCE_CATEGORIES } from '@/config/resourceCategories'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

/** Command types */
export type CommandType =
  | 'resource'     // Navigate to resource type
  | 'namespace'    // Switch namespace
  | 'context'      // Switch cluster/context
  | 'filter'       // Apply filter (from / mode)
  | 'help'         // Show help
  | 'quit'         // Quit (desktop only)
  | 'unknown'      // Unrecognized command

/** Parsed command result */
export interface ParsedCommand {
  type: CommandType
  /** Resource type (for 'resource' type) */
  resource?: string
  /** Namespace name (for 'namespace' type) */
  namespace?: string
  /** Context/cluster name (for 'context' type) */
  context?: string
  /** Filter text (for 'filter' type) */
  filter?: string
  /** Original input */
  raw: string
  /** Is command valid */
  valid: boolean
  /** Error message if invalid */
  error?: string
}

/** Autocomplete suggestion */
export interface CommandSuggestion {
  /** Display text */
  label: string
  /** Value to insert */
  value: string
  /** Description */
  description?: string
  /** Category for grouping */
  category?: string
  /** Icon name */
  icon?: string
}

// ═══════════════════════════════════════════════════════════════════════════
// Resource Aliases (kubectl style)
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Mapping of aliases to canonical resource type names.
 * Includes both short forms and full plural names.
 */
export const RESOURCE_ALIASES: Record<string, string> = {
  // Workloads
  po: 'pods',
  pod: 'pods',
  pods: 'pods',
  deploy: 'deployments',
  deployment: 'deployments',
  deployments: 'deployments',
  rs: 'replicasets',
  replicaset: 'replicasets',
  replicasets: 'replicasets',
  sts: 'statefulsets',
  statefulset: 'statefulsets',
  statefulsets: 'statefulsets',
  ds: 'daemonsets',
  daemonset: 'daemonsets',
  daemonsets: 'daemonsets',
  job: 'jobs',
  jobs: 'jobs',
  cj: 'cronjobs',
  cronjob: 'cronjobs',
  cronjobs: 'cronjobs',
  rc: 'replicationcontrollers',
  replicationcontroller: 'replicationcontrollers',
  replicationcontrollers: 'replicationcontrollers',

  // Config
  cm: 'configmaps',
  configmap: 'configmaps',
  configmaps: 'configmaps',
  secret: 'secrets',
  secrets: 'secrets',
  sa: 'serviceaccounts',
  serviceaccount: 'serviceaccounts',
  serviceaccounts: 'serviceaccounts',
  quota: 'resourcequotas',
  resourcequota: 'resourcequotas',
  resourcequotas: 'resourcequotas',
  limits: 'limitranges',
  limitrange: 'limitranges',
  limitranges: 'limitranges',
  hpa: 'horizontalpodautoscalers',
  horizontalpodautoscaler: 'horizontalpodautoscalers',
  horizontalpodautoscalers: 'horizontalpodautoscalers',
  pdb: 'poddisruptionbudgets',
  poddisruptionbudget: 'poddisruptionbudgets',
  poddisruptionbudgets: 'poddisruptionbudgets',
  vpa: 'verticalpodautoscalers',
  verticalpodautoscaler: 'verticalpodautoscalers',
  verticalpodautoscalers: 'verticalpodautoscalers',
  vpac: 'verticalpodautoscalercheckpoints',
  verticalpodautoscalercheckpoint: 'verticalpodautoscalercheckpoints',
  verticalpodautoscalercheckpoints: 'verticalpodautoscalercheckpoints',
  pc: 'priorityclasses',
  priorityclass: 'priorityclasses',
  priorityclasses: 'priorityclasses',

  // Network
  svc: 'services',
  service: 'services',
  services: 'services',
  ep: 'endpoints',
  endpoint: 'endpoints',
  endpoints: 'endpoints',
  ing: 'ingresses',
  ingress: 'ingresses',
  ingresses: 'ingresses',
  netpol: 'networkpolicies',
  networkpolicy: 'networkpolicies',
  networkpolicies: 'networkpolicies',

  // Storage
  pv: 'persistentvolumes',
  persistentvolume: 'persistentvolumes',
  persistentvolumes: 'persistentvolumes',
  pvc: 'persistentvolumeclaims',
  persistentvolumeclaim: 'persistentvolumeclaims',
  persistentvolumeclaims: 'persistentvolumeclaims',
  sc: 'storageclasses',
  storageclass: 'storageclasses',
  storageclasses: 'storageclasses',

  // Cluster
  no: 'nodes',
  node: 'nodes',
  nodes: 'nodes',
  ns: 'namespaces',
  namespace: 'namespaces',
  namespaces: 'namespaces',
  ev: 'events',
  event: 'events',
  events: 'events',
  cr: 'clusterroles',
  clusterrole: 'clusterroles',
  clusterroles: 'clusterroles',
  crb: 'clusterrolebindings',
  clusterrolebinding: 'clusterrolebindings',
  clusterrolebindings: 'clusterrolebindings',
  role: 'roles',
  roles: 'roles',
  rb: 'rolebindings',
  rolebinding: 'rolebindings',
  rolebindings: 'rolebindings',
  crd: 'customresourcedefinitions',
  customresourcedefinition: 'customresourcedefinitions',
  customresourcedefinitions: 'customresourcedefinitions',
}

/**
 * Special commands that are not resource types
 */
const SPECIAL_COMMANDS: Record<string, CommandType> = {
  help: 'help',
  '?': 'help',
  q: 'quit',
  quit: 'quit',
  exit: 'quit',
}

/**
 * Commands that take an argument
 */
const ARGUMENT_COMMANDS: Record<string, CommandType> = {
  ns: 'namespace',
  namespace: 'namespace',
  ctx: 'context',
  context: 'context',
}

// ═══════════════════════════════════════════════════════════════════════════
// Parser
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Parse a command string into structured format.
 *
 * @param input - Raw command input (without leading ':')
 * @param aliasMap - Optional merged alias map; defaults to RESOURCE_ALIASES when omitted
 * @returns Parsed command result
 */
export function parseCommand(
  input: string,
  aliasMap?: Record<string, string>  // optional override; defaults to RESOURCE_ALIASES
): ParsedCommand {
  const trimmed = input.trim().toLowerCase()
  const parts = trimmed.split(/\s+/)
  const cmd = parts[0] || ''
  const args = parts.slice(1)

  // Empty command
  if (!cmd) {
    return {
      type: 'unknown',
      raw: input,
      valid: false,
      error: 'Empty command',
    }
  }

  // Special commands (help, quit)
  if (SPECIAL_COMMANDS[cmd]) {
    return {
      type: SPECIAL_COMMANDS[cmd],
      raw: input,
      valid: true,
    }
  }

  // Argument commands (ns, ctx)
  if (ARGUMENT_COMMANDS[cmd]) {
    const type = ARGUMENT_COMMANDS[cmd]

    if (args.length === 0) {
      // No argument - could be navigating to namespaces list
      if (cmd === 'ns' || cmd === 'namespace') {
        return {
          type: 'resource',
          resource: 'namespaces',
          raw: input,
          valid: true,
        }
      }
      return {
        type,
        raw: input,
        valid: false,
        error: `${cmd} requires an argument`,
      }
    }

    if (type === 'namespace') {
      return {
        type: 'namespace',
        namespace: args[0],
        raw: input,
        valid: true,
      }
    }

    if (type === 'context') {
      return {
        type: 'context',
        // Remote clusters' display names may contain spaces. Keep the entire argument;
        // the palette resolves it to the stable context key afterwards.
        context: trimmed.slice(cmd.length).trimStart(),
        raw: input,
        valid: true,
      }
    }
  }

  // Resource type command
  const resourceType = (aliasMap ?? RESOURCE_ALIASES)[cmd]
  if (resourceType) {
    return {
      type: 'resource',
      resource: resourceType,
      raw: input,
      valid: true,
    }
  }

  // Unknown command
  return {
    type: 'unknown',
    raw: input,
    valid: false,
    error: `Unknown command: ${cmd}`,
  }
}

/**
 * Parse filter input (from '/' mode).
 *
 * @param input - Filter text
 * @returns Parsed filter command
 */
export function parseFilter(input: string): ParsedCommand {
  return {
    type: 'filter',
    filter: input.trim(),
    raw: input,
    valid: true,
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Autocomplete
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Get popular/common resource shortcuts for quick access.
 */
const POPULAR_RESOURCES: Array<{ alias: string; resource: string; label: string }> = [
  { alias: 'po', resource: 'pods', label: 'Pods' },
  { alias: 'deploy', resource: 'deployments', label: 'Deployments' },
  { alias: 'svc', resource: 'services', label: 'Services' },
  { alias: 'cm', resource: 'configmaps', label: 'ConfigMaps' },
  { alias: 'secret', resource: 'secrets', label: 'Secrets' },
  { alias: 'ing', resource: 'ingresses', label: 'Ingresses' },
  { alias: 'ns', resource: 'namespaces', label: 'Namespaces' },
  { alias: 'node', resource: 'nodes', label: 'Nodes' },
  { alias: 'pvc', resource: 'persistentvolumeclaims', label: 'PVCs' },
  { alias: 'sts', resource: 'statefulsets', label: 'StatefulSets' },
  { alias: 'ds', resource: 'daemonsets', label: 'DaemonSets' },
  { alias: 'job', resource: 'jobs', label: 'Jobs' },
]

/**
 * Dynamic resource from Discovery API
 */
export interface DynamicResource {
  /** Unique key for routing (group.resource or just resource for core) */
  key: string
  /** Resource name (plural, e.g., 'pods', 'certificates') */
  name: string
  /** API group (empty for core, e.g., 'cert-manager.io') */
  group: string
  /** Display label (e.g., 'Pods', 'Certificates') */
  label: string
}

/**
 * A cluster offered by `ctx` autocomplete when its label differs from its key
 * (a remote cluster is keyed by an extension's key but shown by display name). The
 * suggestion shows and matches `label`, and executes `ctx <context>`. A plain
 * string stands for a cluster whose label is its context.
 */
export interface ClusterOption {
  context: string
  label: string
}

/**
 * Get command suggestions based on current input.
 *
 * @param input - Current input text (without leading ':')
 * @param options - Additional options (available namespaces, clusters, dynamic resources)
 * @returns Array of suggestions
 */
export function getCommandSuggestions(
  input: string,
  options?: {
    namespaces?: string[]
    clusters?: ReadonlyArray<string | ClusterOption>
    /** Dynamic resources from Discovery API (for CRDs and non-standard resources) */
    resources?: DynamicResource[]
    /** Optional merged alias map (custom overrides built-in); defaults to RESOURCE_ALIASES */
    aliasMap?: Record<string, string>
  }
): CommandSuggestion[] {
  const trimmed = input.trim().toLowerCase()
  const parts = trimmed.split(/\s+/)
  const cmd = parts[0] || ''
  const args = parts.slice(1)

  // Empty input - show popular resources
  if (!trimmed) {
    return getPopularResourceSuggestions(options?.resources)
  }

  // Namespace command with partial argument
  if ((cmd === 'ns' || cmd === 'namespace') && args.length <= 1) {
    const prefix = args[0] || ''
    return getNamespaceSuggestions(prefix, options?.namespaces)
  }

  // Context command with partial argument
  if (cmd === 'ctx' || cmd === 'context') {
    const prefix = trimmed.slice(cmd.length).trimStart()
    return getContextSuggestions(prefix, options?.clusters)
  }

  // Partial command - filter matching resources and commands
  return getMatchingSuggestions(cmd, options?.resources, options?.aliasMap)
}

/**
 * Get popular resource suggestions for empty input.
 */
function getPopularResourceSuggestions(dynamicResources?: DynamicResource[]): CommandSuggestion[] {
  // Build lookup from resource name to key (for resolving to full keys)
  const nameToKey = new Map<string, string>()
  if (dynamicResources) {
    for (const res of dynamicResources) {
      if (!nameToKey.has(res.name)) {
        nameToKey.set(res.name, res.key)
      }
    }
  }

  return POPULAR_RESOURCES.map(({ alias, resource, label }) => ({
    label: alias,
    value: nameToKey.get(resource) ?? resource,
    description: label,
    category: getCategoryForResource(resource),
    icon: 'box',
  }))
}

/**
 * Get suggestions matching partial input.
 * Searches in static aliases first, then in dynamic resources from Discovery API.
 */
function getMatchingSuggestions(
  prefix: string,
  dynamicResources?: DynamicResource[],
  aliasMap?: Record<string, string>   // optional override; passed from getCommandSuggestions
): CommandSuggestion[] {
  const suggestions: CommandSuggestion[] = []
  const seen = new Set<string>()

  // Build lookup from resource name to key (for resolving aliases to full keys)
  const nameToKey = new Map<string, string>()
  if (dynamicResources) {
    for (const res of dynamicResources) {
      // Prefer first match (usually core API or most common)
      if (!nameToKey.has(res.name)) {
        nameToKey.set(res.name, res.key)
      }
    }
  }

  // Match resource aliases (static, kubectl-style; or custom merged map if provided)
  for (const [alias, resource] of Object.entries(aliasMap ?? RESOURCE_ALIASES)) {
    if (alias.startsWith(prefix) && !seen.has(resource)) {
      seen.add(resource)
      // Use full key from discovery if available, otherwise use canonical resource name
      const value = nameToKey.get(resource) ?? resource
      suggestions.push({
        label: alias,
        value,
        description: formatResourceName(resource),
        category: getCategoryForResource(resource),
        icon: 'box',
      })
    }
  }

  // Match dynamic resources from Discovery API (CRDs, non-standard resources)
  if (dynamicResources) {
    // Count name occurrences to detect real collisions (same name in different API groups)
    const nameCount = new Map<string, number>()
    for (const res of dynamicResources) {
      nameCount.set(res.name, (nameCount.get(res.name) || 0) + 1)
    }

    for (const res of dynamicResources) {
      // Skip if this exact key already added
      if (seen.has(res.key)) continue

      // Check if this resource name has real collisions (multiple API groups)
      const hasCollision = (nameCount.get(res.name) || 0) > 1

      // Skip if already matched via static aliases, unless there's a real collision
      // Real collision = same name exists in multiple API groups (e.g., events core vs events.k8s.io)
      if (seen.has(res.name) && !hasCollision) continue

      // Match by resource name (e.g., 'certificates' matches 'cert')
      if (res.name.startsWith(prefix)) {
        seen.add(res.key)
        const category = res.group ? `Custom (${res.group})` : getCategoryForResource(res.name)
        // Show group in label when there's a collision
        const displayLabel = hasCollision && res.group ? `${res.name} (${res.group})` : res.name
        suggestions.push({
          label: displayLabel,
          value: res.key, // Use unique key for navigation
          description: res.label,
          category,
          icon: res.group ? 'puzzle' : 'box',
        })
      }
    }
  }

  // Match special commands
  if ('help'.startsWith(prefix)) {
    suggestions.push({
      label: 'help',
      value: 'help',
      description: 'Show keyboard shortcuts',
      category: 'Commands',
      icon: 'help-circle',
    })
  }

  // Match argument commands
  if ('ns'.startsWith(prefix) || 'namespace'.startsWith(prefix)) {
    suggestions.push({
      label: 'ns <name>',
      value: 'ns ',
      description: 'Switch namespace',
      category: 'Commands',
      icon: 'folder',
    })
  }

  if ('ctx'.startsWith(prefix) || 'context'.startsWith(prefix)) {
    suggestions.push({
      label: 'ctx <name>',
      value: 'ctx ',
      description: 'Switch cluster',
      category: 'Commands',
      icon: 'server',
    })
  }

  return suggestions.slice(0, 12) // Limit suggestions
}

/**
 * Get namespace suggestions.
 * Shows all namespaces sorted alphabetically, with 'all' always first.
 */
function getNamespaceSuggestions(
  prefix: string,
  namespaces?: string[]
): CommandSuggestion[] {
  const ns = namespaces ?? ['default', 'kube-system', 'kube-public']

  // Sort alphabetically
  const sortedNs = [...ns].sort((a, b) => a.localeCompare(b))

  // Filter by prefix
  const filtered = sortedNs.filter((n) =>
    n.toLowerCase().includes(prefix.toLowerCase())
  )

  // Build suggestions with 'all' first
  const suggestions: CommandSuggestion[] = []

  // Add 'all' option first if it matches
  if ('all'.includes(prefix.toLowerCase())) {
    suggestions.push({
      label: 'ns all',
      value: 'ns all',
      description: 'All namespaces',
      category: 'Namespace',
      icon: 'folder',
    })
  }

  // Add filtered namespaces
  for (const n of filtered) {
    suggestions.push({
      label: `ns ${n}`,
      value: `ns ${n}`,
      description: `Switch to ${n}`,
      category: 'Namespace',
      icon: 'folder',
    })
  }

  return suggestions
}

/**
 * Get context/cluster suggestions.
 * Shows all clusters sorted alphabetically by label. The prefix matches the
 * label or the context: the label is what the user reads, and the context is
 * what Tab-accepting a suggestion puts into the input — matching only the
 * label would empty the list right after Tab on a remote cluster.
 */
function getContextSuggestions(
  prefix: string,
  clusters?: ReadonlyArray<string | ClusterOption>
): CommandSuggestion[] {
  if (!clusters?.length) {
    return [
      {
        label: 'ctx <cluster>',
        value: 'ctx ',
        description: 'No clusters available',
        category: 'Context',
        icon: 'server',
      },
    ]
  }

  const needle = prefix.toLowerCase()
  // Sort alphabetically and filter
  return clusters
    .map((c) => (typeof c === 'string' ? { context: c, label: c } : c))
    .sort((a, b) => a.label.localeCompare(b.label))
    .filter((c) =>
      c.label.toLowerCase().includes(needle) || c.context.toLowerCase().includes(needle))
    .map((c) => ({
      label: `ctx ${c.label}`,
      value: `ctx ${c.context}`,
      description: `Switch to ${c.label}`,
      category: 'Context',
      icon: 'server',
    }))
}

// ═══════════════════════════════════════════════════════════════════════════
// Helpers
// ═══════════════════════════════════════════════════════════════════════════

/**
 * Get category name for a resource type.
 */
function getCategoryForResource(resource: string): string {
  const category = RESOURCE_CATEGORIES[resource]
  if (!category) return 'Custom'

  // Capitalize first letter
  return category.charAt(0).toUpperCase() + category.slice(1)
}

/**
 * Format resource name for display.
 */
function formatResourceName(resource: string): string {
  // Convert plural snake_case to Title Case
  return resource
    .split(/(?=[A-Z])|_/)
    .map((word) => word.charAt(0).toUpperCase() + word.slice(1).toLowerCase())
    .join(' ')
}

/**
 * Resolve alias to canonical resource type.
 *
 * @param alias - Resource alias or name
 * @returns Canonical resource type or undefined
 */
export function resolveResourceAlias(alias: string): string | undefined {
  return RESOURCE_ALIASES[alias.toLowerCase()]
}

/**
 * Check if a string is a valid resource alias.
 */
export function isResourceAlias(str: string): boolean {
  return str.toLowerCase() in RESOURCE_ALIASES
}

/**
 * Get all unique resource types.
 */
export function getAllResourceTypes(): string[] {
  return [...new Set(Object.values(RESOURCE_ALIASES))]
}

/**
 * Get all aliases for a resource type.
 */
export function getAliasesForResource(resource: string): string[] {
  return Object.entries(RESOURCE_ALIASES)
    .filter(([, r]) => r === resource)
    .map(([alias]) => alias)
    .sort((a, b) => a.length - b.length) // Shortest first
}
