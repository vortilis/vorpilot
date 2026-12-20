/**
 * useObjectRead.ts — one object of the form's namespace read with GetResource
 * and reduced at once to the facts the form needs (the key names of a
 * ConfigMap, the ports of a Service, a workload's selector and ports): the
 * object itself — a Secret's values, a pod template — is dropped with the
 * answer.
 *
 * One entry per kind and name (`deployments/web` and `statefulsets/web` are
 * two). A read entry is kept; a refused or failed one is read again on the
 * next load, and `fresh` reads again anyway (a fill from an object that may
 * have changed). The entries live with the form: a namespace or identity
 * change drops them, a late answer — the form closed, the namespace changed —
 * is dropped, and on gRPC-Web the call is aborted. A user who may get but not
 * list still reads a name they typed; a name that does not exist is said so.
 *
 * A cluster-scoped kind (a StorageClass, a PersistentVolume) is read without a
 * namespace, and its entries outlive a namespace change. follow() keeps the
 * objects a form shows facts of read: when the list of them changes and after
 * every reset, so warnings come back after a namespace or identity change
 * without the form watching for either.
 */
import { onScopeDispose, reactive, watch, type Ref } from 'vue'
import { Code, ConnectError } from '@connectrpc/connect'
import { useScoutClient } from '@/services/scoutClient'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { factFailure } from '@/features/clusters/lib/factFetch'

export type ReadStatus = 'loading' | 'ready' | 'denied' | 'missing' | 'failed'

export interface ReadEntry<T> {
  status: ReadStatus
  /** The reduced facts; empty until ready. */
  value: T
}

function isNotFound(err: unknown): boolean {
  if (err instanceof ConnectError) return err.code === Code.NotFound
  return /\bnot ?found\b/i.test(String((err as { message?: string })?.message ?? err))
}

/** What a failed read means. */
export function readFailure(err: unknown): ReadStatus {
  if (isNotFound(err)) return 'missing'
  return factFailure(err).state === 'no-access' ? 'denied' : 'failed'
}

/** An object to read: its plural resource type and its name. */
export interface ObjectRef {
  resourceType: string
  name: string
}

export interface ObjectReadOptions {
  /** false: a cluster-scoped kind, read without a namespace. Default true. */
  namespaced?: boolean
}

export function useObjectRead<T>(
  clusterId: string,
  namespace: Ref<string>,
  /** The facts kept of an object (resourceType: its plural, e.g. "services"). */
  reduce: (resourceType: string, object: Record<string, unknown>) => T,
  empty: () => T,
  options: ObjectReadOptions = {},
) {
  const client = useScoutClient()
  const namespaced = options.namespaced !== false
  // Typed as a plain Map: reactive() would unwrap T's refs, and the facts are plain data.
  const entries = reactive(new Map<string, ReadEntry<T>>()) as Map<string, ReadEntry<T>>
  let epoch = 0
  let controller = new AbortController()
  const followed: (() => readonly ObjectRef[])[] = []

  function loadAll(refs: readonly ObjectRef[]): void {
    for (const ref of refs) if (ref.name) void load(ref.resourceType, ref.name)
  }

  function reset(): void {
    epoch++
    controller.abort()
    controller = new AbortController()
    entries.clear()
    // Read again what the form shows facts of: after the reset, so the epoch is the new one.
    for (const refs of followed) loadAll(refs())
  }

  const id = (resourceType: string, name: string) => `${resourceType}/${name}`

  /** An object's facts, once read (or being read). */
  function entry(resourceType: string, name: string): ReadEntry<T> | undefined {
    return entries.get(id(resourceType, name))
  }

  /**
   * Reads an object: once when read, again after a failure, always with
   * fresh. Resolves to its entry, or undefined when nothing was read (no
   * name, no namespace, a reset meanwhile, a read already running).
   */
  async function load(resourceType: string, name: string, options: { fresh?: boolean } = {}): Promise<ReadEntry<T> | undefined> {
    const get = client.getResource?.bind(client)
    const ns = namespaced ? namespace.value.trim() : ''
    const key = id(resourceType, name)
    const known = entries.get(key) as ReadEntry<T> | undefined
    if (!get || !name || (namespaced && !ns) || known?.status === 'loading') return undefined
    if (known?.status === 'ready' && !options.fresh) return known
    const asked = epoch
    const { signal } = controller
    entries.set(key, { status: 'loading', value: empty() })
    try {
      const answer = await get({ clusterId, namespace: ns, resourceType, name }, signal)
      if (asked !== epoch) return undefined
      entries.set(key, { status: 'ready', value: reduce(resourceType, answer.object) })
    } catch (err) {
      if (asked !== epoch) return undefined
      entries.set(key, { status: readFailure(err), value: empty() })
    }
    return entries.get(key) as ReadEntry<T>
  }

  /**
   * Keeps the objects refs() names read: now, whenever the list changes, and
   * after every reset (namespace, identity). Must be called in the form's scope.
   */
  function follow(refs: () => readonly ObjectRef[]): void {
    followed.push(refs)
    watch(() => refs().map(ref => id(ref.resourceType, ref.name)).join('\n'), () => loadAll(refs()), { immediate: true })
  }

  if (namespaced) watch(namespace, reset)
  onIdentityChange(reset)
  onScopeDispose(() => {
    epoch++
    controller.abort()
  })

  return { entry, load, follow }
}

