/**
 * useQuotaForm.ts — the state of the ResourceQuota create page: the shared
 * form state (useCreateDoc, no schema: the scope fields are the page's) with
 * the quota's rules over it (quotaKinds.ts), the rows of keys made from a
 * kind, a StorageClass or typed, and what the namespace holds: its quotas
 * (all of them apply) and its LimitRanges (whose defaults decide whether pods
 * without requests or limits are refused), both read when the namespace is
 * chosen.
 *
 * The rows live here and are written into spec.hard on every change (with
 * the section fields' keys, which the fields write themselves): a row whose
 * kind, class or value is not complete yet stays out of the object, is
 * something entered (dirty), and is said by the checks. The count/ kinds are
 * the cluster's namespaced kinds people create, from discovery.
 */
import { computed, ref, watch } from 'vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { getAt } from '../createForm/objectPath'
import { clearErrorsUnder, nextRowId, writeValue } from '../createForm/formDoc'
import { othersHere, requiredSubdomainError } from '../createForm/objectNames'
import { isCreatable } from '../createForm/createTargets'
import {
  HARD_PATH, SCOPES_PATH, countKey, hardErrorKey, hardWithRows, initialQuota, limitRangeDefaults, missingDefaults,
  pairChoice, podScopes, priorityChoice, quotaCauseAlias, quotaChecks, quotaTargets, rowErrorKey, rowKey, scopesWithPair,
  selectorWithPriority, type LimitRangeDefaults, type PairChoice, type PriorityChoice, type QuotaRow, type QuotaRowKind,
  type ScopePair,
} from '../createForm/quotaKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useOneTimeList } from './useOneTimeList'
import { MAX_NAMES, PICKERS, nameOf, usePickerList } from './usePickerList'

type Tab = 'main'

export function useQuotaForm(options: PageFormOptions) {
  const { clusterId } = options
  const discovery = useDiscoveryStore()
  const rows = ref<QuotaRow[]>([])

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialQuota(options.namespace), withSchema: false },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...quotaTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => quotaChecks(doc, rows.value),
      causeAlias: quotaCauseAlias,
    }),
  )
  const { doc } = form

  // ─── rows ─────────────────────────────────────────────────────────────────
  function syncRows(): void {
    const hard = hardWithRows(getAt(doc.object, HARD_PATH) as Record<string, unknown> | undefined, rows.value)
    writeValue(doc, HARD_PATH, Object.keys(hard).length > 0 ? hard : undefined)
  }
  watch(rows, syncRows, { deep: true })

  function addRow(kind: QuotaRowKind): void {
    const id = nextRowId()
    const row: QuotaRow = kind === 'count'
      ? { id, kind, target: '', value: '' }
      : kind === 'class' ? { id, kind, className: '', resource: 'requests.storage', value: '' } : { id, kind, key: '', value: '' }
    rows.value = [...rows.value, row]
  }

  /** Changes a row; its errors go (they were about what it held). */
  function updateRow(id: number, patch: Partial<QuotaRow>): void {
    rows.value = rows.value.map(row => {
      if (row.id !== id) return row
      delete doc.errors[rowErrorKey(row)]
      if (rowKey(row)) delete doc.errors[hardErrorKey(rowKey(row))]
      return { ...row, ...patch } as QuotaRow
    })
  }

  function removeRow(id: number): void {
    const row = rows.value.find(r => r.id === id)
    if (row) {
      delete doc.errors[rowErrorKey(row)]
      if (rowKey(row)) delete doc.errors[hardErrorKey(rowKey(row))]
    }
    rows.value = rows.value.filter(r => r.id !== id)
  }

  /** The error a row shows: its own, or the server's on its key. */
  function rowError(row: QuotaRow): string | undefined {
    return doc.errors[rowErrorKey(row)] ?? (rowKey(row) ? doc.errors[hardErrorKey(rowKey(row))] : undefined)
  }

  /** The namespaced kinds people create, for count/ rows: "Deployment (apps)" → count/deployments.apps. */
  const countOptions = computed(() => {
    const out: { value: string; label: string }[] = []
    for (const resource of discovery.resources.values()) {
      if (!resource.namespaced || !isCreatable(resource)) continue
      out.push({ value: countKey(resource), label: resource.group ? `${resource.kind} (${resource.group})` : resource.kind })
    }
    return out.sort((a, b) => a.label.localeCompare(b.label))
  })

  // ─── scopes ───────────────────────────────────────────────────────────────
  // A scope change answers the scope conflicts said on the resources (the next Create checks again).
  function setPair(pair: ScopePair, choice: PairChoice): void {
    writeValue(doc, SCOPES_PATH, scopesWithPair(doc.object, pair, choice))
    clearErrorsUnder(doc, HARD_PATH)
  }
  function setPriority(choice: PriorityChoice): void {
    writeValue(doc, ['spec', 'scopeSelector'], selectorWithPriority(doc.object, choice))
    clearErrorsUnder(doc, HARD_PATH)
  }
  const terminating = computed(() => pairChoice(doc.object, 'terminating'))
  const bestEffort = computed(() => pairChoice(doc.object, 'bestEffort'))
  const priority = computed(() => priorityChoice(doc.object))

  const priorityClasses = usePickerList(clusterId, form.namespace, PICKERS.priorityClasses)
  const storageClasses = usePickerList(clusterId, form.namespace, PICKERS.storageClasses)

  // ─── what the namespace holds ─────────────────────────────────────────────
  const quotas = useOneTimeList<string>(
    clusterId, form.namespace,
    { resourceType: 'resourcequotas', namespaced: true, pageSize: 200, max: MAX_NAMES, eager: true },
    nameOf,
  )
  const limitRanges = useOneTimeList<LimitRangeDefaults>(
    clusterId, form.namespace,
    { resourceType: 'limitranges', namespaced: true, pageSize: 200, max: MAX_NAMES, eager: true },
    limitRangeDefaults,
  )

  const hardKeys = computed(() => Object.keys((getAt(doc.object, HARD_PATH) as Record<string, unknown> | undefined) ?? {}))

  /** Pods refused for lack of a LimitRange default; nothing said unless the LimitRanges were read in full. */
  const defaultWarnings = computed(() => {
    const full = limitRanges.status.value === 'ready' && !limitRanges.truncated.value
    return missingDefaults(hardKeys.value, full ? limitRanges.items.value : null, podScopes(doc.object).length > 0)
  })

  /** "Other quotas here: a, b. All of them apply." */
  const otherQuotas = computed(() => (quotas.status.value === 'ready'
    ? othersHere('quotas', quotas.items.value, quotas.truncated.value, 'All of them apply.')
    : ''))

  return {
    ...form, rows, addRow, updateRow, removeRow, rowError, countOptions, terminating, bestEffort, priority, setPair,
    setPriority, priorityClasses, storageClasses, defaultWarnings, otherQuotas,
    /** Anything typed into a row: a row not complete yet is not in the object, and the leave question must still ask. */
    dirty: () => rows.value.some(row => row.value.trim() || rowKey(row)),
  }
}

export type QuotaForm = ReturnType<typeof useQuotaForm>
