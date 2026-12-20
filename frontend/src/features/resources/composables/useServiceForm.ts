/**
 * useServiceForm.ts — the state of the Service create page: the shared form
 * state (useCreateDoc) with the Service's rules over it (serviceKinds.ts) —
 * its type, ports, selector, the fields Other fields may show for the type —
 * and "Fill from a workload".
 *
 * A type switch that would remove something entered asks first; a change of
 * sessionAffinity or traffic policy removes what it makes refused
 * (sessionAffinityConfig, a health check port) without asking: nothing typed
 * in a hand-made field goes. The name rule depends on the cluster's version
 * (a DNS label from 1.36, before it also starts with a letter).
 *
 * A fill reads the workload fresh each time (it may have changed), keeps only
 * its selector and ports, asks before replacing a selector or ports already
 * entered, and says what it could not take (matchExpressions, no ports). A
 * second press while a read runs is ignored. The lists the fill button
 * offers are made here (useFillLists), with the form.
 */
import { computed, ref, watch } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { RELAXED_SERVICE_NAME_MINOR, objectName, serviceNameError } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { writeValue } from '../createForm/formDoc'
import { atLeast } from '../createForm/workloadKinds'
import {
  applyFill, droppedBySwitch, fillReplaces, initialService, pruneRefused, serviceChecks, serviceSpecOwned, serviceTargets,
  serviceTypeOf, setServiceType, workloadFacts, type ServiceType, type WorkloadFacts,
} from '../createForm/serviceKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useObjectRead } from './useObjectRead'
import { FILL_KINDS, fillProblem, useFillLists, type FillSource } from './useWorkloadFill'

type Tab = 'main'

const emptyFacts = (): WorkloadFacts => ({ selector: {}, hasExpressions: false, ports: [] })

export function useServiceForm(options: PageFormOptions) {
  const dialogs = useActionDialogsStore()
  const relaxedNames = () => atLeast(options.clusterVersion?.(), RELAXED_SERVICE_NAME_MINOR)

  const form = useCreateDoc<Tab>(
    { clusterId: options.clusterId, target: options.target, initial: initialService(options.namespace) },
    ({ doc }) => ({
      anchors: () => [{ path: ['spec'], owned: serviceSpecOwned(doc.object), tab: 'main' }],
      handTargets: () => [...metaTargets<Tab>('main'), ...serviceTargets<Tab>(doc.object, 'main')],
      nameError: () => {
        const name = objectName(doc).trim()
        return name ? serviceNameError(name, relaxedNames()) : 'Required'
      },
      checks: () => serviceChecks(doc.object),
    }),
  )
  const { doc } = form

  const type = computed(() => serviceTypeOf(doc.object))

  // Affinity None takes no sessionAffinityConfig; policy Cluster no health check port.
  watch(
    () => [getAt(doc.object, ['spec', 'sessionAffinity']), getAt(doc.object, ['spec', 'externalTrafficPolicy'])],
    () => pruneRefused(doc),
  )

  /** Switches the type; asks first when the switch would remove something entered. */
  async function chooseType(next: ServiceType): Promise<void> {
    if (next === type.value) return
    const dropped = droppedBySwitch(doc.object, next)
    if (dropped.length > 0) {
      const answer = await dialogs.confirm({
        title: `Change the Service to ${next}?`,
        message: `${next} does not take these fields; they will be removed.`,
        resourceNames: dropped,
        confirmLabel: 'Change',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    setServiceType(doc, next)
  }

  // ─── fill from a workload ──────────────────────────────────────────────────
  const fillLists = useFillLists(options.clusterId, form.namespace, ['deployments', 'statefulsets', 'daemonsets'])
  const reads = useObjectRead<WorkloadFacts>(options.clusterId, form.namespace, (_, object) => workloadFacts(object), emptyFacts)
  const filling = ref(false)
  /** What the last fill says: a warning (left out), or why it could not read. */
  const fillNote = ref('')

  watch(form.namespace, () => { fillNote.value = '' })

  async function fillFrom(source: FillSource, name: string): Promise<void> {
    if (filling.value || !name) return
    const kind = FILL_KINDS[source]
    filling.value = true
    fillNote.value = ''
    try {
      const entry = await reads.load(source, name, { fresh: true })
      if (!entry) return
      if (entry.status !== 'ready') {
        fillNote.value = fillProblem(kind, entry.status)
        return
      }
      const facts = entry.value
      const replaces = fillReplaces(doc.object, facts)
      if (replaces.selector || replaces.ports) {
        const what = replaces.selector && replaces.ports ? 'the selector and ports' : replaces.selector ? 'the selector' : 'the ports'
        const answer = await dialogs.confirm({
          title: `Replace ${what}?`,
          message: `They will be taken from ${kind} ${name}.`,
          resourceNames: [`${kind} ${name}`],
          confirmLabel: 'Replace',
          warning: true,
        })
        if (answer !== 'confirm') return
      }
      applyFill(doc, facts)
      if (!objectName(doc).trim()) writeValue(doc, ['metadata', 'name'], facts.serviceName ?? name)
      const notes: string[] = []
      if (facts.hasExpressions) notes.push("Its selector's matchExpressions are not taken: a Service selects by labels only.")
      if (Object.keys(facts.selector).length === 0) notes.push('The workload has no selector labels to take.')
      if (facts.ports.length === 0) notes.push('The workload declares no ports.')
      if (facts.serviceName && type.value !== 'Headless') notes.push('A StatefulSet\'s Service is usually Headless.')
      fillNote.value = notes.join(' ')
    } finally {
      filling.value = false
    }
  }

  return { ...form, type, chooseType, fillLists, fillFrom, filling, fillNote }
}
