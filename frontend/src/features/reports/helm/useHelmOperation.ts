/**
 * useHelmOperation — one operation dialog's state: the plan (checked when the
 * dialog opens), the run with its progress lines and its result.
 *
 * The operation runs in Scout to its end whatever happens here; closing the
 * dialog only stops listening. Progress keeps the last lines, not the whole
 * account, so a long wait does not grow the page. A run holds the reload guard
 * (lib/reloadGuard.ts): a reload would lose its progress and result.
 */
import { computed, ref, shallowRef } from 'vue'
import { holdReload } from '@/lib/reloadGuard'
import { useScoutClient } from '@/services/scoutClient'
import {
  helmErrorMessage,
  type HelmOperationKind,
  type HelmOperationPlan,
  type HelmOperationRequest,
  type HelmOperationResult,
} from '@/services/adapters/types-helm'
import type { HelmReleaseRef } from './useHelmRelease'

/** Progress lines kept for display. */
export const PROGRESS_LINES = 6

export function useHelmOperation() {
  const client = useScoutClient()
  const plan = shallowRef<HelmOperationPlan | null>(null)
  const planLoading = ref(false)
  const planError = ref('')
  const running = ref(false)
  const progress = ref<string[]>([])
  const result = shallowRef<HelmOperationResult | null>(null)
  const runError = ref('')

  const supported = computed(() => !!client.planHelmOperation && !!client.runHelmOperation)
  /** Nothing in the plan stops the user from confirming. */
  const allowed = computed(() => !!plan.value && !plan.value.blockedReason && plan.value.denied.length === 0)

  function reset() {
    plan.value = null
    planError.value = ''
    progress.value = []
    result.value = null
    runError.value = ''
  }

  async function loadPlan(target: HelmReleaseRef, kind: HelmOperationKind, revision = 0) {
    if (!client.planHelmOperation) return
    reset()
    planLoading.value = true
    try {
      plan.value = await client.planHelmOperation(target.cluster, target.namespace, target.name, kind, revision)
    } catch (err) {
      planError.value = helmErrorMessage(err)
    } finally {
      planLoading.value = false
    }
  }

  /**
   * signal stops listening (the page went away); the operation runs on in
   * Scout. extra carries an upgrade's or an install's own fields: the source,
   * chart and version, a full render and its confirmed subchart versions,
   * whether to create the namespace, and what the preview or the plan showed
   * (revision, digests, a mapping's digest), which the run must still find.
   */
  async function run(
    target: HelmReleaseRef, kind: HelmOperationKind, revision: number, keepHistory = false, valuesYaml = '',
    signal?: AbortSignal,
    extra?: Pick<HelmOperationRequest,
      'source' | 'chartVersion' | 'fullRender' | 'subchartVersions' | 'expectedRevision' | 'chartDigest' | 'subchartDigests' |
      'chart' | 'createNamespace' | 'artifactHubRepository' | 'mappingDigest'>,
  ) {
    if (!client.runHelmOperation || running.value) return
    running.value = true
    progress.value = []
    result.value = null
    runError.value = ''
    const release = holdReload()
    try {
      result.value = await client.runHelmOperation(
        { clusterId: target.cluster, namespace: target.namespace, name: target.name, kind, revision, keepHistory, valuesYaml, ...extra },
        line => { progress.value = [...progress.value, line].slice(-PROGRESS_LINES) },
        signal,
      )
    } catch (err) {
      runError.value = helmErrorMessage(err)
    } finally {
      running.value = false
      release()
    }
  }

  return { plan, planLoading, planError, running, progress, result, runError, supported, allowed, loadPlan, run, reset }
}
