/**
 * usePdbForm.ts — the state of the PodDisruptionBudget create page: the
 * shared form state (useCreateDoc) with the budget's rules over it
 * (pdbKinds.ts), the pods its selector selects now, the namespace's other
 * budgets on those pods, and "Fill from a workload" (a Deployment or a
 * StatefulSet: a ReplicaSet's selector carries its pod-template-hash, so a
 * budget filled from one stops covering the pods after the next rollout).
 *
 * No Other fields: the four fields of the spec are drawn here. The schema is
 * still asked for, only to know whether the cluster takes
 * unhealthyPodEvictionPolicy. A fill names the budget after the workload when
 * it has no name yet, and keeps the workload's replicas for the example under
 * the budget — while the selector is still the one filled; after a change by
 * hand the example goes by the pods selected now.
 */
import { computed, shallowRef, watch } from 'vue'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { derivedName, objectName, requiredSubdomainError } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { writeValue } from '../createForm/formDoc'
import { nodeAt } from '../createForm/schemaView'
import { atLeast } from '../createForm/workloadKinds'
import { isEmptySelector, sameSelector, selectorMatches } from '../createForm/labelSelectors'
import type { SelectorFacts } from '../createForm/selectorFacts'
import {
  EVICTION_POLICY_MINOR, SELECTOR_PATH, budgetExample, budgetKindOf, budgetPath, budgetWarnings, initialPdb, pdbChecks,
  pdbKeep, pdbTargets,
} from '../createForm/pdbKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useSelectedPods } from './useSelectedPods'
import { DISRUPTION_BUDGETS, useNamespacePolicies } from './useNamespacePolicies'
import { useSelectorFill, type FillSource } from './useWorkloadFill'

type Tab = 'main'

export function usePdbForm(options: PageFormOptions) {
  const { clusterId } = options

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialPdb(options.namespace) },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...pdbTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => pdbChecks(doc),
      keep: path => pdbKeep(path),
    }),
  )
  const { doc, schema } = form

  // ─── fill from a workload ─────────────────────────────────────────────────
  const fill = useSelectorFill(clusterId, form.namespace, doc, ['deployments', 'statefulsets'])
  /** The workload the selector was last filled from. */
  const filled = shallowRef<SelectorFacts | null>(null)
  watch(form.namespace, () => { filled.value = null })
  onIdentityChange(() => { filled.value = null })

  async function fillFrom(source: FillSource, name: string): Promise<void> {
    const facts = await fill.fillAt(SELECTOR_PATH, source, name)
    if (!facts) return
    filled.value = facts
    if (!objectName(doc).trim()) writeValue(doc, ['metadata', 'name'], derivedName(name, 'pdb'))
  }

  // ─── the pods it covers, and the other budgets on them ────────────────────
  const selector = () => getAt(doc.object, SELECTOR_PATH)
  const pods = useSelectedPods(clusterId, form.namespace, selector)
  const budgets = useNamespacePolicies(clusterId, form.namespace, DISRUPTION_BUDGETS)
  const selected = computed(() => (pods.status.value === 'ready' ? pods.pods.value : null))

  /** Other budgets on any of the pods selected now (one without a selector covers none). */
  const overlapping = computed(() => {
    const list = selected.value ?? []
    if (list.length === 0) return []
    return budgets.items.value.filter(budget => list.some(pod => selectorMatches(budget.selector, pod.labels))).map(budget => budget.name)
  })

  // ─── the budget ───────────────────────────────────────────────────────────
  const kind = computed(() => budgetKindOf(doc))
  const value = computed(() => getAt(doc.object, budgetPath(kind.value)))
  /** The workload's replicas, while the selector is the one filled from it. */
  const replicas = computed(() => {
    const facts = filled.value
    return facts && sameSelector(facts.selector, selector()) ? facts.replicas : undefined
  })
  const example = computed(() => budgetExample(kind.value, value.value, replicas.value, selected.value))

  const warnings = computed(() => {
    const out = budgetWarnings(kind.value, value.value, selected.value)
    const others = overlapping.value
    if (others.length === 1) out.push(`PodDisruptionBudget ${others[0]} already covers some of these pods: evictions of them will fail.`)
    else if (others.length > 1) out.push(`PodDisruptionBudgets ${others.join(', ')} already cover some of these pods: evictions of them will fail.`)
    return out
  })
  const selectsAll = computed(() => isEmptySelector(selector()))

  /** unhealthyPodEvictionPolicy: on from 1.27, and only when the cluster's schema has it. */
  const evictionPolicyOffered = computed(() => {
    const s = schema.value
    if (!s || !atLeast(options.clusterVersion?.(), EVICTION_POLICY_MINOR)) return false
    const node = nodeAt(s.source, s.root, ['spec'])
    return node?.kind === 'object' && node.properties.includes('unhealthyPodEvictionPolicy')
  })

  return {
    ...form, fill, fillFrom, pods, kind, example, warnings, selectsAll, evictionPolicyOffered,
  }
}

export type PdbForm = ReturnType<typeof usePdbForm>
