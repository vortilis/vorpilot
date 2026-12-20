/**
 * useWorkloadFill.ts — "Fill from a workload" as the forms share it: the lists
 * of a namespace's workloads the button offers (one usePickerList per kind,
 * made by the form, so a form fills from the namespace it names — its own, or
 * the one a NetworkPolicy peer names), and the fill of a label selector at a
 * path from a workload's selector (useSelectorFill).
 *
 * A selector fill reads the workload fresh (it may have changed), asks before
 * replacing a selector already entered, removes the old selector with its
 * drafts (a half-typed label row would otherwise stay) and writes the
 * workload's whole selector, conditions too. A second press while a read runs
 * is ignored. Why a read failed is said under the button of that selector
 * only (a form may have several: a NetworkPolicy's and its peers').
 */
import { ref, watch, type Ref } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { getAt, toFieldPath, type Path } from '../createForm/objectPath'
import { removeField, writeValue, type FormDoc } from '../createForm/formDoc'
import { resolveStableKey, stableKey } from '../createForm/itemIds'
import { cloneObject } from '../createForm/objectBuild'
import { isEmptySelector } from '../createForm/labelSelectors'
import { selectorFacts, type SelectorFacts } from '../createForm/selectorFacts'
import { useObjectRead, type ReadStatus } from './useObjectRead'
import { PICKERS, usePickerList, type PickerList, type PickerSpec } from './usePickerList'

/** The workloads a form may fill from, by resource type, with their kind for the label. */
export const FILL_KINDS = { deployments: 'Deployment', statefulsets: 'StatefulSet', daemonsets: 'DaemonSet' } as const
export type FillSource = keyof typeof FILL_KINDS
export type FillLists = Partial<Record<FillSource, PickerList>>

const PICKER_OF: Record<FillSource, PickerSpec> = {
  deployments: PICKERS.deployments, statefulsets: PICKERS.statefulSets, daemonsets: PICKERS.daemonSets,
}

/** The lists of these kinds in a namespace, read when the button is first opened. Call in the form's scope. */
export function useFillLists(clusterId: string, namespace: Ref<string>, sources: readonly FillSource[]): FillLists {
  return Object.fromEntries(sources.map(source => [source, usePickerList(clusterId, namespace, PICKER_OF[source])]))
}

/** Why a workload could not be read, for the note under the button. */
export function fillProblem(kind: string, status: ReadStatus): string {
  if (status === 'denied') return `You don't have permission to read this ${kind}.`
  if (status === 'missing') return `This ${kind} is not here.`
  return `This ${kind} could not be read.`
}

/** A selector fill from the workloads of one namespace. Call in the form's scope. */
export function useSelectorFill(clusterId: string, namespace: Ref<string>, doc: FormDoc, sources: readonly FillSource[]) {
  const dialogs = useActionDialogsStore()
  const lists = useFillLists(clusterId, namespace, sources)
  const reads = useObjectRead<SelectorFacts | null>(clusterId, namespace, selectorFacts, () => null)
  const filling = ref(false)
  /** Why the last fill could not read its workload, and which selector it was for. */
  const notice = ref<{ at: string; text: string } | null>(null)

  watch(namespace, () => { notice.value = null })

  /** The note under the button of the selector at path. */
  function noteFor(path: Path): string {
    return notice.value?.at === toFieldPath(path) ? notice.value.text : ''
  }

  /**
   * Where the selector of a stable key is now; null when its rule or peer was
   * removed meanwhile, or the peer switched to a variant without it — then
   * nothing is written (a write would bring a removed rule back, or land on
   * another peer).
   */
  function selectorNow(key: string): Path | null {
    const path = resolveStableKey(doc.object, key)
    if (!path || path.some(segment => typeof segment === 'string' && segment.startsWith('#'))) return null
    const owner = getAt(doc.object, path.slice(0, -1))
    if (typeof owner !== 'object' || owner === null || Array.isArray(owner)) return null
    return Object.hasOwn(owner, path[path.length - 1]) ? path : null
  }

  /** Fills the selector at path from a workload; its facts, or null when nothing was filled. */
  async function fillAt(at: Path, source: FillSource, name: string): Promise<SelectorFacts | null> {
    if (filling.value || !name) return null
    const kind = FILL_KINDS[source]
    // The form stays editable during the read and the question: the selector is followed by its elements.
    const key = stableKey(doc.object, at)
    filling.value = true
    notice.value = null
    try {
      const entry = await reads.load(source, name, { fresh: true })
      if (!entry) return null
      let path = selectorNow(key)
      if (!path) return null
      if (entry.status !== 'ready' || !entry.value) {
        notice.value = { at: toFieldPath(path), text: fillProblem(kind, entry.status) }
        return null
      }
      if (!isEmptySelector(getAt(doc.object, path))) {
        const answer = await dialogs.confirm({
          title: 'Replace the selector?',
          message: `It will be taken from ${kind} ${name}.`,
          resourceNames: [`${kind} ${name}`],
          confirmLabel: 'Replace',
          warning: true,
        })
        if (answer !== 'confirm') return null
        path = selectorNow(key)
        if (!path) return null
      }
      removeField(doc, path)
      writeValue(doc, path, cloneObject(entry.value.selector))
      return entry.value
    } finally {
      filling.value = false
    }
  }

  return { lists, filling, noteFor, fillAt }
}
