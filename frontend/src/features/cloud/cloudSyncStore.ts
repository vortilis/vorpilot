/**
 * cloudSyncStore — a sync of the clusters Add from cloud wrote (Desktop),
 * apart from the wizard's state: the sync job over every cloud and what it
 * found (new, gone, changed, not checked), the person's choice of it (changed
 * chosen, new and gone not, when the finding comes), where new clusters go,
 * and the write of the choice with its Undo.
 *
 * Go holds one job at a time, the wizard's or a sync's: starting a sync lets
 * the wizard's work go, and the reverse. The page follows the jobs
 * (useCloudJob) and hands their snapshots in. A store that is new while Go
 * holds a sync or its write takes it up again (adoptActiveJob). A new
 * cluster ignored from here leaves the choice at once; Go marks it.
 */
import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import {
  CancelCloudJob,
  CancelCloudSignIn,
  CloseCloudJob,
  CloudSignIn,
  GetActiveCloudJob,
  GetCloudJob,
  IgnoreCloudCluster,
  PreviewCloudSync,
  RetryCloudUnits,
  StartCloudSync,
  UndoKubeconfigEdit,
  WriteCloudSync,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { backend } from '../../../wailsjs/go/models'
import { endedSnapshot, parseCloudError, retryableUnits, withIgnored } from './cloudModel'
import { savedNameTemplates, type WizardTarget } from './cloudWizardStore'

export type SyncGroup = 'add' | 'replace' | 'delete'

export const useCloudSyncStore = defineStore('cloudSync', () => {
  const actionError = ref('')
  const jobId = ref('')
  const snapshot = shallowRef<backend.CloudJobSnapshot | null>(null)
  /** Go no longer holds the sync (its write replaced it, or it expired): its last snapshot stays. */
  const gone = ref(false)
  const chosen = ref<Record<SyncGroup, string[]>>({ add: [], replace: [], delete: [] })
  const target = ref<WizardTarget>('own')
  const consent = ref<string[]>([])
  /** The identity whose sign-in runs, as "provider\nidentity" ('' for none). */
  const signingIn = ref('')

  const writeJobId = ref('')
  const write = shallowRef<backend.CloudJobSnapshot | null>(null)
  const writeGone = ref(false)
  const undoing = ref(false)
  const undone = ref(false)
  const undoError = ref('')

  const running = computed(() => !gone.value && snapshot.value?.state === 'running')
  /** Go holds the sync and it was not cancelled whole: what failed in it can run again. */
  const retryable = computed(() => !gone.value && !!snapshot.value && snapshot.value.state !== 'cancelled')
  const found = computed(() => snapshot.value?.sync ?? null)
  const clusters = computed(() => new Map((snapshot.value?.clusters ?? []).map(c => [c.key, c])))
  /** The new clusters, as listed; one ignored since is no longer offered. */
  const newClusters = computed(() => (found.value?.new ?? [])
    .map(key => clusters.value.get(key))
    .filter((c): c is backend.CloudCluster => !!c && !c.ignored))
  const chosenCount = computed(() => chosen.value.add.length + chosen.value.replace.length + chosen.value.delete.length)
  const writeRunning = computed(() => !writeGone.value && write.value?.state === 'running')

  async function run<T>(call: () => Promise<T>): Promise<T | undefined> {
    actionError.value = ''
    try {
      return await call()
    } catch (error) {
      actionError.value = parseCloudError(error).message
      return undefined
    }
  }

  /** Starts a sync; what an earlier one found and wrote goes. */
  async function start(): Promise<void> {
    const id = await run(() => StartCloudSync())
    if (!id) return
    clearWrite()
    jobId.value = id
    snapshot.value = null
    gone.value = false
    chosen.value = { add: [], replace: [], delete: [] }
    consent.value = []
  }

  /**
   * Takes a snapshot of the sync. When its finding comes (first, or again
   * after a retry), the changed entries are chosen and nothing else: adding
   * and deleting are the person's to choose.
   */
  function setSnapshot(next: backend.CloudJobSnapshot): void {
    const before = snapshot.value?.sync ?? null
    snapshot.value = next
    if (!next.sync || before) return
    chosen.value = { add: [], replace: next.sync.changed.map(e => e.key), delete: [] }
    consent.value = []
  }

  function lost(): void {
    gone.value = true
    if (snapshot.value) snapshot.value = endedSnapshot(snapshot.value)
  }

  async function cancel(provider: string, identity: string): Promise<void> {
    await run(() => CancelCloudJob(jobId.value, provider, identity))
  }

  async function retry(units: string[]): Promise<void> {
    await run(() => RetryCloudUnits(jobId.value, units))
  }

  /**
   * Signs provider's identity in, then runs again what failed for it while
   * Go holds a sync that can run it: the sync may have been cancelled whole
   * while the person was in the browser.
   */
  async function signIn(provider: string, identity: string): Promise<void> {
    signingIn.value = `${provider}\n${identity}`
    try {
      await CloudSignIn(provider, identity)
    } catch (error) {
      const { code, message } = parseCloudError(error)
      if (code !== 'cancelled') actionError.value = message
      return
    } finally {
      signingIn.value = ''
    }
    if (!retryable.value) return
    const units = retryableUnits(snapshot.value).filter(id => {
      const unit = snapshot.value?.units.find(u => u.id === id)
      return unit?.provider === provider && unit.identity === identity
    })
    if (units.length) await retry(units)
  }

  async function cancelSignIn(): Promise<void> {
    if (signingIn.value) await CancelCloudSignIn()
  }

  function setChosen(group: SyncGroup, key: string, on: boolean): void {
    const rest = chosen.value[group].filter(k => k !== key)
    chosen.value = { ...chosen.value, [group]: on ? [...rest, key] : rest }
  }

  function setConsent(key: string, on: boolean): void {
    const rest = consent.value.filter(k => k !== key)
    consent.value = on ? [...rest, key] : rest
  }

  /** Ignores a new cluster: it leaves the choice and is offered no more. */
  async function ignore(cluster: backend.CloudCluster): Promise<void> {
    const done = await run(async () => {
      await IgnoreCloudCluster(backend.CloudIgnoredCluster.createFrom({
        provider: cluster.provider, id: cluster.id, name: cluster.name, region: cluster.region,
      }))
      return true
    })
    if (!done) return
    if (snapshot.value) snapshot.value = withIgnored(snapshot.value, cluster.provider, cluster.id, true)
    setChosen('add', cluster.key, false)
  }

  /** The write request of the current choice. */
  function request(hashes?: Record<string, string>): backend.CloudSyncRequest {
    return backend.CloudSyncRequest.createFrom({
      jobId: snapshot.value?.id ?? jobId.value,
      add: chosen.value.add, replace: chosen.value.replace, delete: chosen.value.delete,
      names: {}, nameTemplates: savedNameTemplates(), target: target.value,
      consent: consent.value.filter(k => chosen.value.add.includes(k)), hashes,
    })
  }

  /** What the write would do; the refusal is thrown as the caller decides. */
  function preview(): Promise<backend.CloudSyncPreview> {
    return PreviewCloudSync(request())
  }

  /** Starts the write the preview showed; Go lets the sync job go for it (its finding stays here). */
  async function startWrite(shown: backend.CloudSyncPreview): Promise<void> {
    const id = await run(() => WriteCloudSync(request(shown.hashes)))
    if (!id) return
    clearWrite()
    writeJobId.value = id
    lost()
  }

  function setWrite(next: backend.CloudJobSnapshot): void {
    write.value = next
  }

  function writeLost(): void {
    writeGone.value = true
    if (write.value) write.value = endedSnapshot(write.value)
  }

  function clearWrite(): void {
    writeJobId.value = ''
    write.value = null
    writeGone.value = false
    undone.value = false
    undoError.value = ''
  }

  async function undo(): Promise<void> {
    const editId = write.value?.result?.editId
    if (!editId) return
    undoing.value = true
    undoError.value = ''
    try {
      await UndoKubeconfigEdit(editId)
      undone.value = true
    } catch (error) {
      undoError.value = parseCloudError(error).message
    } finally {
      undoing.value = false
    }
  }

  /** Takes up a sync, or its write, Go holds when the store knows none (the page was reloaded). */
  async function adoptActiveJob(): Promise<boolean> {
    if (jobId.value || writeJobId.value) return true
    const id = await GetActiveCloudJob().catch(() => '')
    if (!id || jobId.value || writeJobId.value) return !!(jobId.value || writeJobId.value)
    const taken = await GetCloudJob(id).catch(() => null)
    if (!taken || jobId.value || writeJobId.value) return !!(jobId.value || writeJobId.value)
    if (taken.kind === 'sync') {
      jobId.value = id
      setSnapshot(taken)
      return true
    }
    if (taken.kind === 'sync-write') {
      writeJobId.value = id
      setWrite(taken)
      return true
    }
    return false
  }

  /** Ends and forgets the sync and its write. */
  async function close(): Promise<void> {
    for (const id of [writeJobId.value, jobId.value]) {
      if (id) await CloseCloudJob(id).catch(() => {})
    }
    clearWrite()
    jobId.value = ''
    snapshot.value = null
    gone.value = false
    chosen.value = { add: [], replace: [], delete: [] }
    consent.value = []
    actionError.value = ''
  }

  return {
    actionError, jobId, snapshot, gone, chosen, target, consent, signingIn,
    writeJobId, write, writeGone, undoing, undone, undoError,
    running, retryable, found, clusters, newClusters, chosenCount, writeRunning,
    start, setSnapshot, lost, cancel, retry, signIn, cancelSignIn, setChosen, setConsent, ignore,
    request, preview, startWrite, setWrite, writeLost, clearWrite, undo, adoptActiveJob, close,
  }
})
