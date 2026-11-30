/**
 * useHelmRelease — one release's page: the selected revision in full, its
 * history (on demand, for the History tab) and its failure reason (on demand,
 * for the Failure tab). Changing the revision drops what belonged to the
 * previous one. Lives as long as the page; a late answer for a release or
 * revision the page has left is dropped.
 */
import { ref, shallowRef, watch, type Ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import {
  helmErrorKind,
  helmErrorMessage,
  type HelmReleaseDetail,
  type HelmReleaseFailure,
  type HelmReleaseHistory,
} from '@/services/adapters/types-helm'
import type { HelmLoadError } from './useHelmReleases'

export interface HelmReleaseRef {
  cluster: string
  namespace: string
  name: string
}

function toError(err: unknown): HelmLoadError {
  return { kind: helmErrorKind(err), message: helmErrorMessage(err) }
}

export function useHelmRelease(target: Ref<HelmReleaseRef>) {
  const client = useScoutClient()
  /** 0: the latest revision */
  const revision = ref(0)
  const detail = shallowRef<HelmReleaseDetail | null>(null)
  const history = shallowRef<HelmReleaseHistory | null>(null)
  const failure = shallowRef<HelmReleaseFailure | null>(null)
  const loading = ref(false)
  const historyLoading = ref(false)
  const failureLoading = ref(false)
  const error = ref<HelmLoadError | null>(null)
  const historyError = ref<HelmLoadError | null>(null)
  const failureError = ref<HelmLoadError | null>(null)
  let generation = 0

  function key(): string {
    const t = target.value
    return `${t.cluster}/${t.namespace}/${t.name}/${revision.value}`
  }

  async function loadDetail(): Promise<void> {
    const t = target.value
    if (!t.cluster || !t.name || !client.getHelmRelease) return
    const mine = ++generation
    loading.value = true
    error.value = null
    try {
      const result = await client.getHelmRelease(t.cluster, t.namespace, t.name, revision.value)
      if (mine === generation) detail.value = result
    } catch (err) {
      if (mine === generation) {
        detail.value = null
        error.value = toError(err)
      }
    } finally {
      if (mine === generation) loading.value = false
    }
  }

  async function loadHistory(): Promise<void> {
    const t = target.value
    if (!t.cluster || !t.name || !client.getHelmReleaseHistory) return
    const at = key()
    historyLoading.value = true
    historyError.value = null
    try {
      const result = await client.getHelmReleaseHistory(t.cluster, t.namespace, t.name)
      if (at === key()) history.value = result
    } catch (err) {
      if (at === key()) historyError.value = toError(err)
    } finally {
      if (at === key()) historyLoading.value = false
    }
  }

  async function loadFailure(): Promise<void> {
    const t = target.value
    if (!t.cluster || !t.name || !client.getHelmReleaseFailure) return
    const at = key()
    failureLoading.value = true
    failureError.value = null
    try {
      const result = await client.getHelmReleaseFailure(t.cluster, t.namespace, t.name, revision.value)
      if (at === key()) failure.value = result
    } catch (err) {
      if (at === key()) failureError.value = toError(err)
    } finally {
      if (at === key()) failureLoading.value = false
    }
  }

  /** Reloads what the page holds: the revision, and history and failure if loaded. */
  async function refresh(): Promise<void> {
    const hadHistory = history.value !== null
    const hadFailure = failure.value !== null
    await loadDetail()
    if (hadHistory) void loadHistory()
    if (hadFailure) void loadFailure()
  }

  watch(target, () => {
    revision.value = 0
    detail.value = null
    history.value = null
    failure.value = null
    void loadDetail()
  }, { immediate: true, deep: true })

  watch(revision, () => {
    failure.value = null
    failureError.value = null
    void loadDetail()
  })

  return {
    revision, detail, history, failure,
    loading, historyLoading, failureLoading,
    error, historyError, failureError,
    loadHistory, loadFailure, refresh,
  }
}
