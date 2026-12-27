/**
 * useKubeconfigLoadProblem — why the Desktop's kubeconfig files do not load,
 * in Go's words (the file and what is wrong, never its content); '' when they
 * load, and always '' off Desktop, where there are no kubeconfig files.
 *
 * Two cases, one question. Scout on Desktop starts with no clusters when the
 * files do not load (StartWithUnloadableKubeconfig); and files broken while
 * it runs leave the clusters of the last load listed — they learn of it only
 * at their next health check, and an unreachable one never does. So Go is
 * asked whenever the live list changes (a fixed file brings or changes its
 * clusters), when the window comes back into focus (as after editing the file
 * in an editor), and on refresh() — the cluster switcher calls it when it
 * opens, the moment someone looks. Reading a few small files each time.
 * While the list reconnects ('loading' on a wake or a visible tab) nothing is
 * asked and the last answer stays, so the page does not flicker; an answer
 * overtaken by a newer question is dropped.
 *
 * One instance is shared by every component using it (the cluster switcher
 * and the page shown with no cluster): one question to Go per trigger.
 */
import { computed, readonly, ref, watch, type ComputedRef, type Ref } from 'vue'
import { createSharedComposable, useEventListener } from '@vueuse/core'
import { isDesktopMode } from '@/composables/usePlatform'
import { useClustersStore } from '@/stores/clustersStore'
import { KubeconfigLoadProblem } from '../../../wailsjs/go/backend/ScoutBackend'

export interface KubeconfigLoadProblemState {
  /** Why the files do not load; '' when they do. */
  problem: Readonly<Ref<string>>
  /** The live cluster list is empty, on Desktop or not; the problem, if any, is why. */
  noClusters: ComputedRef<boolean>
  /** Asks again now. */
  refresh: () => void
}

function kubeconfigLoadProblem(): KubeconfigLoadProblemState {
  const problem = ref('')
  const clustersStore = useClustersStore()
  const noClusters = computed(() => clustersStore.status === 'live' && clustersStore.clusters.length === 0)
  if (!isDesktopMode()) {
    return { problem: readonly(problem), noClusters, refresh: () => {} }
  }

  let request = 0

  async function check(): Promise<void> {
    if (clustersStore.status !== 'live') return
    const id = ++request
    try {
      const answer = await KubeconfigLoadProblem()
      if (id === request) problem.value = answer
    } catch (e) {
      console.error('[useKubeconfigLoadProblem] Failed to ask why the kubeconfig does not load:', e)
      if (id === request) problem.value = ''
    }
  }

  watch(() => [clustersStore.status, clustersStore.clusters.length], () => void check(), { immediate: true })
  useEventListener(window, 'focus', () => void check())
  return {
    problem: readonly(problem),
    noClusters,
    refresh: () => void check(),
  }
}

export const useKubeconfigLoadProblem = createSharedComposable(kubeconfigLoadProblem)
