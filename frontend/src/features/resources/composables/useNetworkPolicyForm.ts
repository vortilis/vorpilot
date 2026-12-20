/**
 * useNetworkPolicyForm.ts — the state of the NetworkPolicy create page: the
 * shared form state (useCreateDoc, no schema: every field of the spec is drawn
 * by hand, so Other fields would be empty) with the policy's rules over it
 * (networkPolicyKinds.ts), the pods its selector selects now, the namespace's
 * other policies on those pods, and "Fill from a workload".
 *
 * A fill of the policy's own selector names the policy after the workload
 * when it has no name yet, and keeps the workload's ports to suggest in
 * ingress rules (in egress a port is the destination's, not these pods').
 * A peer's fill in this namespace uses the same lists; one in another named
 * namespace has its own (NetworkPolicyPeerEditor). A direction change that
 * would remove rules asks first; "Allow all" asks before it replaces rules.
 */
import { computed, shallowRef, watch } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { onIdentityChange } from '@/composables/useIdentityChange'
import { derivedName, objectName, requiredSubdomainError } from '../createForm/objectNames'
import { getAt, type Path } from '../createForm/objectPath'
import { writeValue } from '../createForm/formDoc'
import { atLeast } from '../createForm/workloadKinds'
import { selectorMatches } from '../createForm/labelSelectors'
import type { SelectorFacts } from '../createForm/selectorFacts'
import {
  END_PORT_MINOR, allowAll, allowDns, allowsAll, directionState, dnsWarning, initialNetworkPolicy, networkPolicyChecks,
  networkPolicyKeep, networkPolicyTargets, rulesOf, setDirectionState, type Direction, type DirectionState,
} from '../createForm/networkPolicyKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useSelectedPods } from './useSelectedPods'
import { NETWORK_POLICIES, useNamespacePolicies } from './useNamespacePolicies'
import { useSelectorFill, type FillSource } from './useWorkloadFill'

type Tab = 'main'

export const POD_SELECTOR_PATH: Path = ['spec', 'podSelector']

export function useNetworkPolicyForm(options: PageFormOptions) {
  const dialogs = useActionDialogsStore()
  const { clusterId } = options

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialNetworkPolicy(options.namespace), withSchema: false },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...networkPolicyTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => networkPolicyChecks(doc.object),
      keep: path => networkPolicyKeep(path),
    }),
  )
  const { doc } = form

  // ─── fill from a workload ─────────────────────────────────────────────────
  const fill = useSelectorFill(clusterId, form.namespace, doc, ['deployments', 'statefulsets', 'daemonsets'])
  /** The workload the policy's pods were last filled from: its ports are suggested in ingress rules. */
  const filled = shallowRef<SelectorFacts | null>(null)
  watch(form.namespace, () => { filled.value = null })
  onIdentityChange(() => { filled.value = null })

  async function fillPods(source: FillSource, name: string): Promise<void> {
    const facts = await fill.fillAt(POD_SELECTOR_PATH, source, name)
    if (!facts) return
    filled.value = facts
    if (!objectName(doc).trim()) writeValue(doc, ['metadata', 'name'], derivedName(name, 'policy'))
  }

  /** A peer's pods (path: the peer) filled from a workload of this namespace; the name stays. */
  async function fillPeer(peer: Path, source: FillSource, name: string): Promise<void> {
    await fill.fillAt([...peer, 'podSelector'], source, name)
  }

  // ─── the pods it applies to, and the other policies on them ───────────────
  const pods = useSelectedPods(clusterId, form.namespace, () => getAt(doc.object, POD_SELECTOR_PATH))
  const policies = useNamespacePolicies(clusterId, form.namespace, NETWORK_POLICIES)
  /** Other policies of the namespace on any of the pods selected now (no podSelector selects every pod). */
  const alsoApplies = computed(() => {
    const selected = pods.status.value === 'ready' ? pods.pods.value : []
    if (selected.length === 0) return []
    return policies.items.value
      .filter(policy => selected.some(pod => selectorMatches(policy.selector ?? {}, pod.labels)))
      .map(policy => policy.name)
  })

  // ─── directions ───────────────────────────────────────────────────────────
  async function confirmRules(direction: Direction, title: string): Promise<boolean> {
    const count = rulesOf(doc.object, direction).length
    const answer = await dialogs.confirm({
      title,
      message: 'What they allow will be removed.',
      resourceNames: [`${count} ${direction.toLowerCase()} ${count === 1 ? 'rule' : 'rules'}`],
      confirmLabel: 'Remove',
      warning: true,
    })
    return answer === 'confirm'
  }

  /** Puts a direction in a state; asks first when that removes its rules. */
  async function chooseDirection(direction: Direction, state: DirectionState): Promise<void> {
    const current = directionState(doc.object, direction)
    if (current === state) return
    if (current === 'allow' && !(await confirmRules(direction, `Remove the ${direction.toLowerCase()} rules?`))) return
    setDirectionState(doc, direction, state)
  }

  /** "Allow all"; asks first when it replaces rules. */
  async function chooseAllowAll(direction: Direction): Promise<void> {
    if (allowsAll(doc.object, direction)) return
    if (directionState(doc.object, direction) === 'allow'
      && !(await confirmRules(direction, `Replace the ${direction.toLowerCase()} rules with "Allow all"?`))) return
    allowAll(doc, direction)
  }

  const dnsMissing = computed(() => dnsWarning(doc.object))
  const endPortOffered = computed(() => atLeast(options.clusterVersion?.(), END_PORT_MINOR))

  return {
    ...form, fill, filled, fillPods, fillPeer, pods, alsoApplies,
    chooseDirection, chooseAllowAll, dnsMissing, allowDns: () => allowDns(doc), endPortOffered,
  }
}

export type NetworkPolicyForm = ReturnType<typeof useNetworkPolicyForm>
