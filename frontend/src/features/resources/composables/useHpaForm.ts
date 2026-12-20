/**
 * useHpaForm.ts — the state of the HorizontalPodAutoscaler create page: the
 * shared form state (useCreateDoc) with the autoscaler's rules over it
 * (hpaKinds.ts), the lists of targets, and the facts read of the target
 * (replicas, requests, owner) and of the namespace's autoscalers, for the
 * warnings those give.
 *
 * The target is read while it is named (useObjectRead.follow: again after a
 * namespace or identity change). The autoscaler's name follows the target's
 * until the user types another. Whether the cluster serves the metrics API is
 * taken once, when the page mounts (discovery is ready then). A metric row of
 * one container is offered from 1.27 (before, the server dropped it) and when
 * the schema has it; Pods, Object and External rows need the schema, which
 * draws them.
 */
import { computed, watch } from 'vue'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { objectName, requiredSubdomainError } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import { writeValue } from '../createForm/formDoc'
import { initialObject, nodeAt } from '../createForm/schemaView'
import { atLeast } from '../createForm/workloadKinds'
import {
  METRICS_PATH, TARGET_PATH, hpaAnchors, hpaChecks, hpaTargets, initialHpa, metricRows, metricWarnings, scaleTargetFacts,
  setMetricChoice, targetRef, targetWarnings, type MetricChoice, type ScaleTargetFacts,
} from '../createForm/hpaKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useObjectRead } from './useObjectRead'
import { PICKERS, usePickerList } from './usePickerList'

type Tab = 'main'

/** A metric of one container (ContainerResource) is kept by the server from this minor (on by default; GA in 1.30). */
export const CONTAINER_METRIC_MINOR = 27

export function useHpaForm(options: PageFormOptions) {
  const discovery = useDiscoveryStore()
  const { clusterId } = options

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialHpa(options.namespace) },
    ({ doc }) => ({
      anchors: () => hpaAnchors<Tab>(doc.object, 'main'),
      handTargets: () => [...metaTargets<Tab>('main'), ...hpaTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => hpaChecks(doc.object),
    }),
  )
  const { doc, schema } = form

  /** By group and resource: "pods" alone is the core kind. */
  const metricsApi = Boolean(discovery.getResource('metrics.k8s.io.pods'))

  const pickers = {
    Deployment: usePickerList(clusterId, form.namespace, PICKERS.deployments),
    StatefulSet: usePickerList(clusterId, form.namespace, PICKERS.statefulSets),
    ReplicaSet: usePickerList(clusterId, form.namespace, PICKERS.replicaSets),
    autoscalers: usePickerList(clusterId, form.namespace, PICKERS.autoscalers),
  }

  // ─── the target ───────────────────────────────────────────────────────────
  const ref = computed(() => targetRef(doc.object))
  const reads = useObjectRead<ScaleTargetFacts | null>(clusterId, form.namespace, (_, object) => scaleTargetFacts(object), () => null)
  reads.follow(() => (ref.value ? [ref.value] : []))
  const targetEntry = computed(() => (ref.value ? reads.entry(ref.value.resourceType, ref.value.name) : undefined))
  const facts = computed(() => (targetEntry.value?.status === 'ready' ? targetEntry.value.value : null))

  // The namespace's autoscalers, to find one already on the target: read once a target is named.
  watch([() => ref.value?.name, pickers.autoscalers.status], ([name, status]) => {
    if (name && status === 'idle') pickers.autoscalers.open()
  }, { immediate: true })

  // The name follows the target's until the user types another.
  let followed = ''
  watch(() => String(getAt(doc.object, [...TARGET_PATH, 'name']) ?? '').trim(), name => {
    const current = objectName(doc).trim()
    if (current && current !== followed) return
    writeValue(doc, ['metadata', 'name'], name || undefined)
    followed = name
  })

  const targetNotes = computed(() => {
    const target = ref.value
    if (!target) return []
    if (targetEntry.value?.status === 'missing') {
      // A list read in full says so at the picker already; a read alone (no list) says it here.
      const list = pickers[target.kind]
      return list.status.value === 'ready' && !list.truncated.value ? [] : [`This ${target.kind} is not here.`]
    }
    const autoscalers = pickers.autoscalers.status.value === 'ready' ? pickers.autoscalers.notes.value : {}
    return targetWarnings(facts.value, target.kind, target.name, autoscalers)
  })

  // ─── metric rows ──────────────────────────────────────────────────────────
  const containerOffered = computed(() => {
    const s = schema.value
    if (!s || !atLeast(options.clusterVersion?.(), CONTAINER_METRIC_MINOR)) return false
    const node = nodeAt(s.source, s.root, [...METRICS_PATH, 0])
    return node?.kind === 'object' && node.properties.includes('containerResource')
  })

  /** A schema-drawn source's start: its required fields. */
  function seed(sourceKey: string): Record<string, unknown> {
    const s = schema.value
    const node = s ? nodeAt(s.source, s.root, [...METRICS_PATH, 0, sourceKey]) : null
    return s && node?.kind === 'object' ? initialObject(s.source, node) : {}
  }

  function chooseMetric(index: number, next: MetricChoice): void {
    setMetricChoice(doc, index, next, seed)
  }

  /** The warnings of each row, by index. */
  const rowNotes = computed(() => metricRows(doc.object).map(row => metricWarnings(row, facts.value, metricsApi)))

  return {
    ...form, pickers, facts, targetNotes, containerOffered, chooseMetric, rowNotes,
  }
}

export type HpaForm = ReturnType<typeof useHpaForm>
