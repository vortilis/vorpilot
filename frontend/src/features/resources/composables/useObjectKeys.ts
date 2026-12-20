/**
 * useObjectKeys.ts — the keys of a ConfigMap or Secret the create page offers
 * where a key is picked (an env var from a key, a volume's items): one read
 * of the picked object (useObjectRead) when the key list is first opened.
 *
 * Only the key names are kept; the values (a Secret's data) are dropped with
 * the answer. A ConfigMap's binaryData keys are kept apart: a volume can make
 * files of them, an env var cannot (the kubelet reads data only). Reading,
 * retrying, and dropping on a namespace or identity change are useObjectRead's.
 */
import type { Ref } from 'vue'
import { useObjectRead, type ReadStatus } from './useObjectRead'

export type KeySource = 'configmaps' | 'secrets'

export type KeysStatus = ReadStatus

export interface ObjectKeysEntry {
  status: KeysStatus
  /** data keys: what an env var may name. */
  keys: string[]
  /** A ConfigMap's binaryData keys: files only. */
  binaryKeys: string[]
}

type Keys = Pick<ObjectKeysEntry, 'keys' | 'binaryKeys'>

const sorted = (names: Iterable<string>) => [...names].sort((a, b) => a.localeCompare(b))

function namesOf(map: unknown): string[] {
  return typeof map === 'object' && map !== null ? Object.keys(map) : []
}

/** The key names of a ConfigMap (data, binaryData) or a Secret (data). */
export function keysOf(source: KeySource, object: Record<string, unknown>): Keys {
  return {
    keys: sorted(namesOf(object.data)),
    binaryKeys: source === 'configmaps' ? sorted(namesOf(object.binaryData)) : [],
  }
}

/** The hint under a key list that could not be read. */
export function keysProblem(source: KeySource, status: KeysStatus | undefined): string {
  const kind = source === 'secrets' ? 'Secret' : 'ConfigMap'
  if (status === 'denied') return `You don't have permission to read this ${kind}; type the key.`
  if (status === 'missing') return `This ${kind} is not here; it may not exist yet. Type the key.`
  if (status === 'failed') return `This ${kind} could not be read; type the key.`
  return ''
}

export function useObjectKeys(clusterId: string, namespace: Ref<string>) {
  const read = useObjectRead<Keys>(
    clusterId, namespace, (source, object) => keysOf(source as KeySource, object), () => ({ keys: [], binaryKeys: [] }),
  )

  /** The keys of an object, once read (or being read). */
  function entry(source: KeySource, name: string): ObjectKeysEntry | undefined {
    const found = read.entry(source, name)
    return found && { status: found.status, ...found.value }
  }

  /** Reads the keys of an object: once when read, again after a failure. */
  async function load(source: KeySource, name: string): Promise<void> {
    await read.load(source, name)
  }

  return { entry, load }
}

export type ObjectKeys = ReturnType<typeof useObjectKeys>
