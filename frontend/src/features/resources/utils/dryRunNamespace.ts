/**
 * dryRunNamespace.ts — Suppress false-positive dry-run failures for namespaces
 * created within the same manifest.
 *
 * Server-side dry-run validates each document independently against live cluster
 * state; it never materialises a Namespace that the manifest itself creates. So a
 * multi-doc manifest that creates `Namespace/foo` and places a Pod into `foo`
 * reports `namespaces "foo" not found` for the Pod on dry-run — a false positive
 * that resolves on real apply (the Namespace applies first, see yamlApplyOrder.ts).
 * `kubectl apply --dry-run=server` has the same blind spot.
 *
 * These helpers partition such expected failures out of the blocking set so the
 * deploy flow doesn't scare the user with errors that won't actually happen.
 *
 * The same blind spot hits a Pod whose ServiceAccount the manifest creates in
 * an existing namespace (the Shell set): the ServiceAccount admission
 * plugin refuses it with Forbidden "error looking up service account <ns>/<sa>:
 * serviceaccount "<sa>" not found". Matched on that exact message, and only for
 * a ServiceAccount the manifest itself provides.
 *
 * And an object of a CustomResourceDefinition the manifest itself defines:
 * a dry-run creates no CRD, so the type is unknown ("resource type
 * not found", or the API server's 404); on a real apply Scout waits for the CRD
 * and applies the object. Matched by the object's group and Kind against the
 * manifest's CRDs, and only for a not-found refusal.
 */
import { parseManifest } from '@/lib/manifestYaml'
import type { ParsedDocument } from './yamlValidation'
import type {
  ApplyManifestResponse,
  ResourceApplyResult,
} from '@/services/adapters/types-actions'

/** Matches the API server's `namespaces "X" not found` (singular or plural form). */
const NS_NOT_FOUND_RE = /namespaces?\s+"([^"]+)"\s+not found/i

/** Matches the ServiceAccount admission plugin's `error looking up service account NS/NAME: ... not found`. */
const SA_NOT_FOUND_RE = /error looking up service account ([^/\s:]+)\/([^/\s:]+): serviceaccounts?\s+"[^"]+"\s+not found/i

/**
 * Collect the names of Namespaces the manifest itself creates.
 * These are exactly the namespaces a dry-run cannot see but a real apply creates.
 */
export function collectManifestNamespaces(documents: ParsedDocument[]): Set<string> {
  const names = new Set<string>()
  for (const doc of documents) {
    if (doc.identity?.kind === 'Namespace' && doc.identity.name) {
      names.add(doc.identity.name)
    }
  }
  return names
}

/**
 * Collect the ServiceAccounts the manifest itself creates, as `namespace/name`.
 * Pass the documents of the manifest as it will be applied (after namespace
 * injection): a ServiceAccount without a namespace cannot be matched.
 */
export function collectManifestServiceAccounts(documents: ParsedDocument[]): Set<string> {
  const keys = new Set<string>()
  for (const doc of documents) {
    if (doc.identity?.kind === 'ServiceAccount' && doc.identity.name && doc.identity.namespace) {
      keys.add(`${doc.identity.namespace}/${doc.identity.name}`)
    }
  }
  return keys
}

/** Matches a refusal for a type the cluster does not serve yet (Scout's resolution, or a 404). */
const TYPE_NOT_FOUND_RE = /resource type not found|could not find the requested resource/i

/** "{group}/{Kind}" of a Kind in an apiVersion ("v1" → core, group ""). */
function kindKey(apiVersion: string, kind: string): string {
  const slash = apiVersion.lastIndexOf('/')
  return `${slash < 0 ? '' : apiVersion.slice(0, slash)}/${kind}`
}

/**
 * Collect the types the manifest's own CustomResourceDefinitions define, as
 * "{group}/{Kind}" — the objects a dry-run cannot resolve but a real apply does.
 */
export function collectManifestKinds(documents: ParsedDocument[]): Set<string> {
  const keys = new Set<string>()
  for (const doc of documents) {
    if (doc.identity?.kind !== 'CustomResourceDefinition') continue
    try {
      const spec = (parseManifest(doc.content) as { spec?: { group?: unknown; names?: { kind?: unknown } } } | null)?.spec
      if (typeof spec?.group === 'string' && typeof spec.names?.kind === 'string') {
        keys.add(`${spec.group}/${spec.names.kind}`)
      }
    } catch {
      // An unparsable CRD defines nothing the dry-run could be excused for.
    }
  }
  return keys
}

/** Result of splitting dry-run failures into genuine vs. expected-false-positive. */
export interface DryRunPartition {
  /** FAILED results that are genuine problems and must block / warn. */
  realFailures: ResourceApplyResult[]
  /** FAILED results that only fail because their namespace is created by this manifest. */
  suppressed: ResourceApplyResult[]
  /** FAILED results that only fail because their ServiceAccount is created by this manifest. */
  suppressedServiceAccount: ResourceApplyResult[]
  /** FAILED results that only fail because this manifest defines their CRD. */
  suppressedKind: ResourceApplyResult[]
}

/**
 * Split dry-run FAILED results into genuine failures vs. false positives caused
 * by a namespace or a ServiceAccount this manifest creates.
 *
 * A result is suppressed iff: status === 'FAILED' and its errorMessage is
 * - `namespaces "X" not found` with `X` one of `providedNamespaces`, or
 * - `error looking up service account NS/NAME: ... not found` with `NS/NAME`
 *   one of `providedServiceAccounts`, or
 * - a type-not-found refusal of an object whose group/Kind is one of
 *   `providedKinds` (collectManifestKinds).
 * All other FAILED results (including different errors on a resource whose
 * namespace happens to be provided) stay in realFailures.
 */
export function partitionDryRunFailures(
  result: ApplyManifestResponse,
  providedNamespaces: Set<string>,
  providedServiceAccounts: Set<string> = new Set(),
  providedKinds: Set<string> = new Set(),
): DryRunPartition {
  const realFailures: ResourceApplyResult[] = []
  const suppressed: ResourceApplyResult[] = []
  const suppressedServiceAccount: ResourceApplyResult[] = []
  const suppressedKind: ResourceApplyResult[] = []

  for (const r of result.results ?? []) {
    if (r.status !== 'FAILED') continue
    const nsMatch = r.errorMessage ? NS_NOT_FOUND_RE.exec(r.errorMessage) : null
    const saMatch = r.errorMessage ? SA_NOT_FOUND_RE.exec(r.errorMessage) : null
    const typeMissing = !!r.errorMessage && TYPE_NOT_FOUND_RE.test(r.errorMessage)
    if (saMatch && providedServiceAccounts.has(`${saMatch[1]}/${saMatch[2]}`)) {
      suppressedServiceAccount.push(r)
    } else if (nsMatch && providedNamespaces.has(nsMatch[1])) {
      suppressed.push(r)
    } else if (typeMissing && providedKinds.has(kindKey(r.apiVersion, r.kind))) {
      suppressedKind.push(r)
    } else {
      realFailures.push(r)
    }
  }

  return { realFailures, suppressed, suppressedServiceAccount, suppressedKind }
}

/**
 * Build a single human-readable info line for the confirm dialog describing the
 * resources whose dry-run validation was deferred to real apply. Returns null
 * when nothing was suppressed.
 */
export function buildSuppressedInfoLine(
  suppressed: ResourceApplyResult[]
): string | null {
  if (suppressed.length === 0) return null

  const resources = suppressed.map((r) => `${r.kind}/${r.name}`).join(', ')
  const namespaces = [...new Set(suppressed.map((r) => r.namespace).filter(Boolean))]
  const nsClause =
    namespaces.length === 1
      ? `namespace "${namespaces[0]}"`
      : `namespaces ${namespaces.map((n) => `"${n}"`).join(', ')}`

  // U+2139 INFORMATION SOURCE — mirrors the ✓/⚠ glyphs used elsewhere in dialogs.
  return `ℹ ${resources} — validated after ${nsClause} is created`
}

/**
 * The info lines of a partition for the confirm dialog: deferred by a namespace
 * the manifest creates, then by a ServiceAccount it creates.
 */
export function buildSuppressedInfoLines(partition: DryRunPartition): string[] {
  const lines: string[] = []
  const nsLine = buildSuppressedInfoLine(partition.suppressed)
  if (nsLine) lines.push(nsLine)
  if (partition.suppressedServiceAccount.length > 0) {
    const resources = partition.suppressedServiceAccount.map((r) => `${r.kind}/${r.name}`).join(', ')
    lines.push(`ℹ ${resources} — validated after its ServiceAccount is created`)
  }
  if (partition.suppressedKind.length > 0) {
    const resources = partition.suppressedKind.map((r) => `${r.kind}/${r.name}`).join(', ')
    lines.push(`ℹ ${resources} — validated after its CustomResourceDefinition is created`)
  }
  return lines
}
