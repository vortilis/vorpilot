/**
 * shellPodRender.ts — names and namespace for the built-in Shell pod set.
 *
 * The Shell template names its ServiceAccount, RoleBinding and Pod `vorp-shell`
 * and leaves the namespace out. At deploy (and undeploy — the same function,
 * so both reach the same objects) the base name becomes `vorp-shell-<id>`:
 * - a known user (where people are told apart): `<user part>-<hash6>`, the user part
 *   being the OIDC name reduced to [a-z0-9-] and the hash taken of the original
 *   name, so `alice.b` and `alice-b` differ;
 * - anonymous (Desktop, Server CE): 8 random hex chars, created once and kept
 *   in localStorage (one per install on Desktop, one per browser on CE);
 * - unknown identity: no id — the caller waits for the session, since a random
 *   name now would not be found by an undeploy once the user is named.
 *
 * Only what still carries the base name is renamed (metadata.name, the
 * ServiceAccount subject of a binding, the Pod's serviceAccountName): whatever
 * the person renamed in their copy of the template is theirs. The binding
 * subject takes the ServiceAccount document's actual namespace — an explicit
 * namespace there is not overridden by the injection — so it never points at a
 * ServiceAccount that is not there.
 *
 * Re-serialised documents lose YAML comments (as in yamlNamespace.ts); only the
 * manifest being applied is affected, never the stored template.
 */
import { fnv1aHex } from '@/lib/fnv1a'
import { parseManifestDocument, stringifyManifest } from '@/lib/manifestYaml'
import type { IdentityState } from '@/composables/useIdentityState'
import { injectNamespaceToManifest } from './yamlNamespace'
import { splitMultiDocYaml } from './yamlValidation'

// ============================================================
// Constants
// ============================================================

/** Name the Shell template gives its ServiceAccount, RoleBinding and Pod. */
export const SHELL_POD_BASE_NAME = 'vorp-shell'
/** localStorage key of the anonymous (Desktop / CE) shell pod id. */
export const SHELL_POD_ID_KEY = 'vorp:shell-pod-id'
export const SHELL_OWNER_LABEL = 'vorpilot.io/shell-owner'
export const MANAGED_BY_LABEL = 'app.kubernetes.io/managed-by'
export const MANAGED_BY_VALUE = 'vorpilot'
/** Full OIDC name of the person who deployed the set (where people are told apart). */
export const OWNER_ANNOTATION = 'vorpilot.io/owner'

/** `vorp-shell-` (11) + 45 + `-` + 6 = 63, the DNS label limit. */
const USER_PART_MAX = 45
const USER_HASH_LEN = 6
const RANDOM_ID = /^[0-9a-f]{8}$/

const BINDING_KINDS = new Set(['RoleBinding', 'ClusterRoleBinding'])

// ============================================================
// Names
// ============================================================

/**
 * Reduce a user name to a DNS-label fragment: lowercase, [a-z0-9-] only (any
 * other character becomes `-`), no repeated or edge `-`, at most 45 chars.
 * Empty when nothing ASCII survives.
 */
export function sanitizeNamePart(user: string): string {
  return user
    .toLowerCase()
    .replace(/[^a-z0-9-]/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, USER_PART_MAX)
    .replace(/-+$/, '')
}

/** `vorp-shell-<id>` — the name of every object of the set. */
export function shellPodName(id: string): string {
  return `${SHELL_POD_BASE_NAME}-${id}`
}

type IdStorage = Pick<Storage, 'getItem' | 'setItem'>

/** Anonymous id when localStorage is unavailable: lives until a reload. */
let memoryId: string | null = null

/** Test hook: forget the in-memory anonymous id. */
export function __resetShellPodIdForTests(): void {
  memoryId = null
}

function browserStorage(): IdStorage | null {
  try {
    return localStorage
  } catch {
    return null
  }
}

function randomId(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(4))
  return Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

function anonymousId(storage: IdStorage | null): string {
  try {
    const stored = storage?.getItem(SHELL_POD_ID_KEY)
    if (stored && RANDOM_ID.test(stored)) return stored
  } catch {
    // Storage unavailable: fall through to the in-memory id.
  }
  const id = memoryId ?? randomId()
  memoryId = id
  try {
    storage?.setItem(SHELL_POD_ID_KEY, id)
  } catch {
    // Storage unavailable: the id lives in memory until a reload.
  }
  return id
}

/**
 * The id of this person's Shell set, or null while the identity is unknown.
 *
 * @param identity - from useIdentityState
 * @param user - session.user (the OIDC name) when identity is 'user'
 * @param storage - where the anonymous id lives (localStorage by default)
 */
export function shellPodId(
  identity: IdentityState,
  user: string,
  storage: IdStorage | null = browserStorage(),
): string | null {
  if (identity === 'unknown') return null
  if (identity === 'user') {
    const hash = fnv1aHex(user).slice(0, USER_HASH_LEN)
    const part = sanitizeNamePart(user)
    return part ? `${part}-${hash}` : hash
  }
  return anonymousId(storage)
}

// ============================================================
// Manifest helpers
// ============================================================

type Obj = Record<string, unknown>

interface Doc {
  raw: string
  /** Parsed object, or null when the document did not parse to a mapping. */
  obj: Obj | null
}

function isObj(v: unknown): v is Obj {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/** Split into documents; comment-only documents are dropped, as in yamlNamespace.ts. */
function parseDocs(yaml: string): Doc[] {
  const docs: Doc[] = []
  for (const rawDoc of splitMultiDocYaml(yaml)) {
    if (!rawDoc.content.trim()) continue
    try {
      const parsed = parseManifestDocument(rawDoc.content)
      if (parsed.errors.length > 0) {
        docs.push({ raw: rawDoc.content, obj: null })
        continue
      }
      const value = parsed.toJS() as unknown
      if (value === null || value === undefined) continue
      docs.push({ raw: rawDoc.content, obj: isObj(value) ? value : null })
    } catch {
      docs.push({ raw: rawDoc.content, obj: null })
    }
  }
  return docs
}

function joinDocs(docs: string[]): string {
  return docs.map((d) => (d.endsWith('\n') ? d : d + '\n')).join('---\n')
}

function metadataOf(obj: Obj): Obj {
  if (!isObj(obj.metadata)) obj.metadata = {}
  return obj.metadata as Obj
}

// ============================================================
// Render
// ============================================================

export interface ShellRenderOptions {
  /** From shellPodId — never null here. */
  id: string
  /** Namespace selected in the context. */
  namespace: string
  /** OIDC name (where people are told apart); recorded as an annotation. */
  owner?: string
  /** Discovery check, as for injectNamespaceToManifest. */
  isNamespaced: (resourceType: string) => boolean
}

/**
 * Put the Shell set into `namespace` under `vorp-shell-<id>`: namespace
 * injection first, then the renames, owner labels and annotation.
 */
export function renderShellManifest(content: string, opts: ShellRenderOptions): string {
  const docs = parseDocs(injectNamespaceToManifest(content, opts.namespace, opts.isNamespaced))
  const name = shellPodName(opts.id)

  // The ServiceAccount's namespace after injection: the binding subject must
  // point where the ServiceAccount actually is.
  const sa = docs.find(
    (d) => d.obj?.kind === 'ServiceAccount' && isObj(d.obj.metadata) && d.obj.metadata.name === SHELL_POD_BASE_NAME,
  )
  const saNamespace = sa?.obj && isObj(sa.obj.metadata) ? (sa.obj.metadata.namespace as string | undefined) : undefined

  const out = docs.map((d) => {
    const obj = d.obj
    if (!obj || typeof obj.kind !== 'string') return d.raw

    const meta = metadataOf(obj)
    if (meta.name === SHELL_POD_BASE_NAME) meta.name = name
    meta.labels = {
      ...(isObj(meta.labels) ? meta.labels : {}),
      [SHELL_OWNER_LABEL]: opts.id,
      [MANAGED_BY_LABEL]: MANAGED_BY_VALUE,
    }
    if (opts.owner) {
      meta.annotations = { ...(isObj(meta.annotations) ? meta.annotations : {}), [OWNER_ANNOTATION]: opts.owner }
    }

    if (BINDING_KINDS.has(obj.kind) && Array.isArray(obj.subjects)) {
      const fallbackNs = saNamespace ?? (meta.namespace as string | undefined) ?? opts.namespace
      for (const subject of obj.subjects) {
        if (isObj(subject) && subject.kind === 'ServiceAccount' && subject.name === SHELL_POD_BASE_NAME) {
          subject.name = name
          subject.namespace = fallbackNs
        }
      }
    }

    if (obj.kind === 'Pod' && isObj(obj.spec)) {
      const spec = obj.spec
      if (spec.serviceAccountName === SHELL_POD_BASE_NAME) spec.serviceAccountName = name
      // Deprecated alias some manifests still carry.
      if (spec.serviceAccount === SHELL_POD_BASE_NAME) spec.serviceAccount = name
    }

    return stringifyManifest(obj)
  })

  return joinDocs(out)
}

/** Drop every document of `kind`; the others are kept byte for byte. */
export function removeDocsByKind(manifest: string, kind: string): string {
  return joinDocs(parseDocs(manifest).filter((d) => d.obj?.kind !== kind).map((d) => d.raw))
}

/**
 * The Pod `podName` of `manifest` alone, renamed `<podName>-chk` — dry-run as a
 * create, it tells an immutable-field refusal of an update (the Pod is valid,
 * recreate it) from a real error in the spec (keep the running Pod). Null when
 * the manifest has no such Pod.
 */
export function renamePodForCheck(manifest: string, podName: string): string | null {
  const pod = parseDocs(manifest).find(
    (d) => d.obj?.kind === 'Pod' && isObj(d.obj.metadata) && d.obj.metadata.name === podName,
  )
  if (!pod?.obj) return null
  const meta = metadataOf(pod.obj)
  meta.name = `${podName}-chk`
  return joinDocs([stringifyManifest(pod.obj)])
}
