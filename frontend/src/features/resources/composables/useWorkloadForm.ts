/**
 * useWorkloadForm.ts — the state of the create page for one workload kind:
 * the shared form (useCreateDoc: the object, the schema for "Other fields",
 * the checks, where a server error lands, the manifest) with the workload's
 * spec over it — its anchors and hand-made fields (workloadOwnership.ts), the
 * values that follow the name, the Scheduling section's draft and the pod
 * label rows.
 *
 * One instance per page (the page is mounted while open). Without a schema
 * (an older hub, a failure) the hand-made sections still work, Other fields
 * are not offered and fields gated by version stay hidden.
 *
 * Fields a cluster's version runs only from some release (sidecar containers,
 * CronJob timeZone, a hook's sleep) are offered when the schema has them AND
 * the version is new enough: an API server with the feature gate off keeps the
 * field in its schema but drops it from the object without a word.
 */
import { computed, ref, shallowRef, watch, type ComputedRef } from 'vue'
import { clearErrorsUnder, rowsToMap, writeValue, type Row } from '../createForm/formDoc'
import { formFromPodSpec, podSpecFieldsFromForm, type AffinityForm } from '../affinity/affinityModel'
import { getAt, toFieldPath, type Path } from '../createForm/objectPath'
import { nodeAt } from '../createForm/schemaView'
import {
  SIDECAR_MINOR, SLEEP_MINOR, TIME_ZONE_MINOR, atLeast, containersPath, initialWorkload, nameError, objectName, selectorPath,
  syncDerived, templateLabelsPath, type WorkloadKind,
} from '../createForm/workloadKinds'
import { anchorsOf, handTargets, handlerless, missingRequired, type TabId } from '../createForm/workloadOwnership'
import { storageCauseAlias } from '../createForm/pvcKinds'
import type { CreateTarget } from '../createForm/createTargets'
import { useCreateDoc, type CreateSchema } from './useCreateDoc'

export type WorkloadSchema = CreateSchema

export interface WorkloadFormOptions {
  clusterId: string
  target: CreateTarget
  kind: WorkloadKind
  namespace: string
  /** The cluster's Kubernetes version ("v1.30.2"), when known. */
  clusterVersion: () => string | undefined
}

/**
 * A copy without the null parts the Affinity model writes for "remove this"
 * (it builds merge patches for the Affinity dialog). Empty objects are left
 * to the manifest's pruning; a new form never holds the empty labelSelector
 * ("every pod") the model keeps when it reads one from an existing workload.
 */
function withoutNulls<T>(value: T): T {
  if (Array.isArray(value)) return value.map(withoutNulls) as T
  if (typeof value !== 'object' || value === null) return value
  const out: Record<string, unknown> = {}
  for (const [key, child] of Object.entries(value)) if (child !== null) out[key] = withoutNulls(child)
  return out as T
}

function hasProperty(schema: WorkloadSchema | null, path: Path, name: string): boolean {
  if (!schema) return false
  const node = nodeAt(schema.source, schema.root, path)
  return node?.kind === 'object' && node.properties.includes(name)
}

export function useWorkloadForm(options: WorkloadFormOptions) {
  const { kind } = options
  /** The pod template labels the user adds; the selector's are added to them (syncDerived). */
  const podLabelRows = ref<Row[]>([])

  const form = useCreateDoc<TabId>(
    { clusterId: options.clusterId, target: options.target, initial: initialWorkload(kind, options.namespace) },
    ({ doc }) => ({
      anchors: () => anchorsOf(kind, doc.object, sidecarSupported.value),
      handTargets: () => handTargets(kind, doc.object, sidecarSupported.value),
      nameError: () => nameError(doc, kind),
      // A claim template's size, as the server spells it.
      causeAlias: storageCauseAlias,
      checks: () => {
        const errors: Record<string, string> = {}
        if (kind.name === 'CronJob' && !String(getAt(doc.object, ['spec', 'schedule']) ?? '').trim()) {
          errors['spec.schedule'] = 'Required'
        }
        for (const path of missingRequired(kind, doc.object)) errors[path] ??= 'Required'
        for (const [path, error] of Object.entries(handlerless(kind, doc.object))) errors[path] ??= error
        const labels = templateLabelsPath(kind)
        const podLabels = rowsToMap(podLabelRows.value)
        if (labels && podLabels.error) errors[toFieldPath(labels)] ??= podLabels.error
        return errors
      },
    }),
  )
  const { doc, schema } = form

  // Typed: the spec above reads it, and inference would go round in a circle.
  const sidecarSupported: ComputedRef<boolean> = computed(() =>
    atLeast(options.clusterVersion(), SIDECAR_MINOR) && hasProperty(schema.value, [...containersPath(kind, true), 0], 'restartPolicy'))
  const timeZoneSupported = computed(() =>
    kind.name === 'CronJob' && atLeast(options.clusterVersion(), TIME_ZONE_MINOR) && hasProperty(schema.value, ['spec'], 'timeZone'))
  const sleepSupported = computed(() =>
    atLeast(options.clusterVersion(), SLEEP_MINOR) && hasProperty(schema.value, [...containersPath(kind), 0, 'lifecycle', 'preStop'], 'sleep'))

  // ─── scheduling ───────────────────────────────────────────────────────────
  /**
   * The Scheduling section's draft: the Affinity editors' form (half-typed
   * rows, empty groups). What it writes goes into the pod spec on every edit;
   * the draft is not rebuilt from the object while the page lives.
   */
  const affinity = shallowRef<AffinityForm>(formFromPodSpec(undefined))
  function setAffinity(next: AffinityForm): void {
    affinity.value = next
    const fields = podSpecFieldsFromForm(next)
    for (const key of ['nodeSelector', 'affinity', 'tolerations'] as const) {
      const value = fields[key]
      writeValue(doc, [...kind.podSpec, key], value === null ? undefined : withoutNulls(value))
      // An error on a row (tolerations[0]) answered by this edit goes too.
      clearErrorsUnder(doc, [...kind.podSpec, key])
    }
  }

  // ─── values that follow the name ──────────────────────────────────────────
  /** The container the object starts with: the one that follows its name. */
  const nameFollower = (getAt(doc.object, containersPath(kind)) as object[])[0] ?? null
  watch(
    () => [
      objectName(doc),
      JSON.stringify(getAt(doc.object, selectorPath()) ?? null),
      JSON.stringify(podLabelRows.value),
      doc.drafts.size,
    ],
    () => syncDerived(doc, kind, podLabelRows.value, nameFollower),
    { immediate: true },
  )

  /** The user's pod label rows after an edit; their errors on the labels go. */
  function setPodLabelRows(rows: Row[]): void {
    podLabelRows.value = rows
    const labels = templateLabelsPath(kind)
    if (labels) delete doc.errors[toFieldPath(labels)]
  }

  /** Entered state the object does not show: pod label rows, a scheduling draft that changed. */
  const initialAffinity = JSON.stringify(affinity.value)
  const dirty = () => podLabelRows.value.length > 0 || JSON.stringify(affinity.value) !== initialAffinity

  return {
    doc, podLabelRows, generalErrors: form.generalErrors, schema, schemaLoading: form.schemaLoading,
    sidecarSupported, timeZoneSupported, sleepSupported, nameFollower, tabsWithErrors: form.tabsWithErrors,
    namespace: form.namespace, validate: form.validate, interpret: form.interpret, manifest: form.manifest,
    setPodLabelRows, affinity, setAffinity, dirty,
  }
}

export type WorkloadForm = ReturnType<typeof useWorkloadForm>
