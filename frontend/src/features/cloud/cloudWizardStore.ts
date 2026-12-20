/**
 * cloudWizardStore — the add-from-cloud wizard's state (Desktop): the cloud,
 * the identities, the cloud's notes on them and their sign-ins (one can serve
 * a group, an AWS SSO session), the scopes chosen per identity (its default
 * scope first; or all of them, listed by the discovery itself; both taken from
 * the identity's connection for sync when it has one, which the discovery
 * replaces when asked to remember it), the discovery and its clusters, the
 * clusters chosen and their names, the clusters the person ignores and the
 * connections (kept by Go, of every cloud), the name template of each
 * cloud (kept in localStorage for the next runs once Go took it), the target
 * file and its preview, and the write. It lives with the app, not the page:
 * leaving the page and coming back finds the wizard where it was (the jobs
 * live in Go, which keeps a finished one for half an hour). A new discovery
 * drops what came after the scopes.
 *
 * Every call to Go goes through here; a refusal arrives as "<class>:
 * <sentence>" (cloudModel.parseCloudError) and the store acts on the class.
 * The page follows the jobs (useCloudJob) and hands their snapshots in, and
 * says when Go no longer holds one: a job lost while it ran counts as ended.
 * Go holds one job at a time, so starting the write lets the discovery go
 * (its clusters stay in Go for the write and those after it, not its units):
 * from then on its progress shows as it was, without retries.
 *
 * A store that is new while Go still holds a job (the page was reloaded)
 * takes that job up again (adoptActiveJob).
 */
import { computed, ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import {
  CancelCloudJob,
  CancelCloudSignIn,
  CloseCloudJob,
  CloudSignIn,
  DeleteCloudConnection,
  GetActiveCloudJob,
  GetCloudConnections,
  GetCloudIdentities,
  GetCloudIgnored,
  GetCloudJob,
  GetCloudScopes,
  GetCloudTools,
  IgnoreCloudCluster,
  PreviewCloudWrite,
  RetryCloudUnits,
  SetCloudConnection,
  StartCloudDiscovery,
  UndoKubeconfigEdit,
  UnignoreCloudCluster,
  WriteCloudClusters,
} from '../../../wailsjs/go/backend/ScoutBackend'
import { backend } from '../../../wailsjs/go/models'
import { endedSnapshot, parseCloudError, providerTerms, retryableUnits, selectable, withAdded, withIgnored } from './cloudModel'

/** Where the name templates the person set are kept, by cloud. */
const NAME_TEMPLATES_KEY = 'vorp:cloud-name-templates'

/** The name templates kept for the next runs, by cloud (a sync's write uses them too). */
export function savedNameTemplates(): Record<string, string> {
  try {
    const saved = JSON.parse(localStorage.getItem(NAME_TEMPLATES_KEY) ?? '{}') as unknown
    if (!saved || typeof saved !== 'object' || Array.isArray(saved)) return {}
    return Object.fromEntries(Object.entries(saved).filter(([, v]) => typeof v === 'string')) as Record<string, string>
  } catch {
    return {}
  }
}

export const WIZARD_STEPS = ['provider', 'identities', 'scopes', 'clusters', 'write', 'result'] as const
export type WizardStep = typeof WIZARD_STEPS[number]
export type WizardTarget = 'own' | 'default'

export interface CloudRefusal {
  code: string
  message: string
}

/** A cluster to ignore: its cloud and id are its key, its name and region are shown. */
export type IgnoreTarget = Pick<backend.CloudIgnoredCluster, 'provider' | 'id' | 'name' | 'region'>

function ignoredKey(provider: string, id: string): string {
  return `${provider}\n${id}`
}

export const useCloudWizardStore = defineStore('cloudWizard', () => {
  const step = ref<WizardStep>('provider')
  const actionError = ref('')

  const tools = shallowRef<backend.CloudProviderInfo[] | null>(null)
  const toolsLoading = ref(false)
  const provider = ref('')

  const identities = shallowRef<backend.CloudIdentity[]>([])
  /** The cloud's notes on what it does not list (AWS keys exported without a profile). */
  const identityNotes = shallowRef<string[]>([])
  const identitiesLoading = ref(false)
  const identitiesError = ref('')
  const chosenIdentities = ref<string[]>([])
  /** The identity whose sign-in runs ('' for none). */
  const signingIn = ref('')
  const signInErrors = ref<Record<string, string>>({})

  const scopes = ref<Record<string, backend.CloudScope[]>>({})
  const scopesLoading = ref<Record<string, boolean>>({})
  const scopesErrors = ref<Record<string, CloudRefusal>>({})
  const chosenScopes = ref<Record<string, string[]>>({})
  /** Identities whose every scope is listed, those added to the cloud later too; their chosen ones go along. */
  const allScopes = ref<Record<string, boolean>>({})
  /** Identities kept as connections for sync once their sign-in check passes. */
  const remember = ref<Record<string, boolean>>({})

  /** The connections for sync, of every cloud. */
  const connections = shallowRef<backend.CloudConnection[]>([])

  /** The clusters the person ignores, of every cloud, in the order they were ignored. */
  const ignored = shallowRef<backend.CloudIgnoredCluster[]>([])
  /** The clusters (ignoredKey) whose ignoring is being changed. */
  const ignoring = ref<string[]>([])

  const discoveryJobId = ref('')
  const discovery = shallowRef<backend.CloudJobSnapshot | null>(null)
  /** Go no longer holds the discovery job (the write replaced it, or it expired): its last snapshot stays, read-only. */
  const discoveryGone = ref(false)
  const selected = ref<string[]>([])

  const names = ref<Record<string, string>>({})
  const target = ref<WizardTarget>('own')
  const consent = ref<string[]>([])
  /** The name templates the person set, by cloud; a cloud without one uses its default. */
  const nameTemplates = ref<Record<string, string>>(savedNameTemplates())
  const nameTemplate = computed(() => nameTemplates.value[provider.value] ?? providerTerms(provider.value).nameTemplate)

  const writeJobId = ref('')
  const write = shallowRef<backend.CloudJobSnapshot | null>(null)
  /** Go no longer holds the write job (it expired): its last snapshot stays. */
  const writeGone = ref(false)
  const undoing = ref(false)
  const undone = ref(false)
  const undoError = ref('')

  const clusters = computed(() => discovery.value?.clusters ?? [])
  const discoveryRunning = computed(() => !discoveryGone.value && discovery.value?.state === 'running')
  const writeRunning = computed(() => !writeGone.value && write.value?.state === 'running')
  /** The scopes the discovery would list: for an identity with all of them, those listed so far. */
  const scopeCount = computed(() => chosenIdentities.value.reduce((n, id) =>
    n + (allScopes.value[id] ? scopes.value[id]?.length ?? 0 : chosenScopes.value[id]?.length ?? 0), 0))
  /** Whether a chosen identity has scopes to list, or all of them. */
  const canList = computed(() => chosenIdentities.value.some(id => allScopes.value[id] || (chosenScopes.value[id]?.length ?? 0) > 0))

  /** Whether step can be shown with what the wizard holds. */
  function reachable(to: WizardStep): boolean {
    switch (to) {
      case 'provider': return true
      case 'identities': return !!provider.value
      case 'scopes': return !!provider.value && chosenIdentities.value.length > 0
      case 'clusters': return !!discovery.value || (!!discoveryJobId.value && !discoveryGone.value)
      case 'write': return !!discovery.value && selected.value.length > 0 && !writeRunning.value
      case 'result': return !!writeJobId.value || !!write.value
    }
  }

  async function run<T>(call: () => Promise<T>): Promise<T | undefined> {
    actionError.value = ''
    try {
      return await call()
    } catch (error) {
      actionError.value = parseCloudError(error).message
      return undefined
    }
  }

  async function loadTools(): Promise<void> {
    toolsLoading.value = true
    try {
      tools.value = (await run(() => GetCloudTools())) ?? tools.value
    } finally {
      toolsLoading.value = false
    }
  }

  /** Picks the cloud; another one starts the wizard over after this step. */
  async function chooseProvider(name: string): Promise<void> {
    if (name !== provider.value) {
      await forgetJobs()
      provider.value = name
      identities.value = []
      identityNotes.value = []
      chosenIdentities.value = []
      signInErrors.value = {}
      scopes.value = {}
      scopesErrors.value = {}
      chosenScopes.value = {}
      allScopes.value = {}
      remember.value = {}
    }
    step.value = 'identities'
    await Promise.all([loadIdentities(), loadConnections()])
  }

  async function loadIdentities(): Promise<void> {
    identitiesLoading.value = true
    identitiesError.value = ''
    try {
      const listed = await GetCloudIdentities(provider.value)
      identities.value = listed?.identities ?? []
      identityNotes.value = listed?.notes ?? []
      const known = new Set(identities.value.map(i => i.id))
      chosenIdentities.value = chosenIdentities.value.filter(id => known.has(id))
      const fallback = identities.value.find(i => i.default)
      if (chosenIdentities.value.length === 0 && fallback) chosenIdentities.value = [fallback.id]
    } catch (error) {
      identitiesError.value = parseCloudError(error).message
    } finally {
      identitiesLoading.value = false
    }
  }

  function setIdentity(id: string, on: boolean): void {
    const rest = chosenIdentities.value.filter(i => i !== id)
    chosenIdentities.value = on ? [...rest, id] : rest
  }

  /**
   * The chosen identities one sign-in of identity serves: those of its
   * sign-in group (an AWS SSO session), or itself.
   */
  function signedInTogether(identity: string): string[] {
    const group = identities.value.find(i => i.id === identity)?.signInGroup
    if (!group) return [identity]
    const members = new Set(identities.value.filter(i => i.signInGroup === group).map(i => i.id))
    return chosenIdentities.value.filter(id => id !== identity && members.has(id)).concat(identity)
  }

  /**
   * Signs identity in; then what failed for it, and for the identities the
   * same sign-in serves, is asked again: their scopes, and the discovery's
   * units of them while Go still holds a discovery that can run them (not one
   * cancelled whole).
   */
  async function signIn(identity: string): Promise<void> {
    signingIn.value = identity
    signInErrors.value = { ...signInErrors.value, [identity]: '' }
    try {
      await CloudSignIn(provider.value, identity)
    } catch (error) {
      const { code, message } = parseCloudError(error)
      if (code !== 'cancelled') signInErrors.value = { ...signInErrors.value, [identity]: message }
      return
    } finally {
      signingIn.value = ''
    }
    const served = new Set(signedInTogether(identity))
    await Promise.all([...served].filter(id => scopesErrors.value[id]).map(id => loadScopes(id)))
    if (!discoveryRetryable()) return
    const units = retryableUnits(discovery.value).filter(id => served.has(discovery.value?.units.find(u => u.id === id)?.identity ?? ''))
    if (units.length) await retry(units)
  }

  /** Whether the discovery's failed units can run again. */
  function discoveryRetryable(): boolean {
    return !!discoveryJobId.value && !discoveryGone.value && !!discovery.value && discovery.value.state !== 'cancelled'
  }

  async function cancelSignIn(): Promise<void> {
    if (signingIn.value) await CancelCloudSignIn()
  }

  async function loadScopes(identity: string): Promise<void> {
    scopesLoading.value = { ...scopesLoading.value, [identity]: true }
    const errors = { ...scopesErrors.value }
    delete errors[identity]
    scopesErrors.value = errors
    try {
      const listed = (await GetCloudScopes(provider.value, identity)) ?? []
      const first = !(identity in chosenScopes.value)
      scopes.value = { ...scopes.value, [identity]: listed }
      // When its scopes first come, an identity with a connection takes its
      // scopes and flags, any other the scope its CLI uses by default — not
      // again after the person chose or cleared them.
      const connection = connectionOf(identity)
      const defaults = listed.filter(s => s.default).map(s => s.id)
      if (first && connection) {
        setScopes(identity, [])
        for (const id of connection.scopes ?? []) addScope(identity, id)
        setAllScopes(identity, connection.allScopes)
        setRemember(identity, true)
      } else if (first && defaults.length) {
        setScopes(identity, defaults)
      }
    } catch (error) {
      scopesErrors.value = { ...scopesErrors.value, [identity]: parseCloudError(error) }
    } finally {
      scopesLoading.value = { ...scopesLoading.value, [identity]: false }
    }
  }

  /** Goes to the scopes, listing those of identities not listed yet. */
  function openScopes(): void {
    step.value = 'scopes'
    for (const identity of chosenIdentities.value) {
      if (!scopes.value[identity] && !scopesLoading.value[identity]) void loadScopes(identity)
    }
  }

  function setScopes(identity: string, ids: string[]): void {
    chosenScopes.value = { ...chosenScopes.value, [identity]: [...new Set(ids)] }
  }

  /** Lists every scope of identity, as the discovery finds them, or only the chosen ones. */
  function setAllScopes(identity: string, on: boolean): void {
    allScopes.value = { ...allScopes.value, [identity]: on }
  }

  /** Keeps identity and its scopes as a connection for sync, or not, once the discovery checks its sign-in. */
  function setRemember(identity: string, on: boolean): void {
    remember.value = { ...remember.value, [identity]: on }
  }

  /** The connection of the current cloud's identity, if it has one. */
  function connectionOf(identity: string): backend.CloudConnection | undefined {
    return connections.value.find(c => c.provider === provider.value && c.identity === identity)
  }

  /** Reads the connections again; the binding never refuses, so a refusal shown stays. */
  async function loadConnections(): Promise<void> {
    connections.value = (await GetCloudConnections().catch(() => null)) ?? connections.value
  }

  /** Lists all of a connection's scopes in a sync, or only its own; one without scopes of its own stays all. */
  async function setConnectionAll(connection: backend.CloudConnection, all: boolean): Promise<void> {
    await run(() => SetCloudConnection(backend.CloudConnection.createFrom({ ...connection, allScopes: all })))
    await loadConnections()
  }

  async function removeConnection(connection: backend.CloudConnection): Promise<void> {
    await run(() => DeleteCloudConnection(connection.provider, connection.identity))
    await loadConnections()
  }

  /** Adds a scope typed by hand to identity's list and choice. */
  function addScope(identity: string, id: string): void {
    const list = scopes.value[identity] ?? []
    if (!list.some(s => s.id === id)) {
      scopes.value = { ...scopes.value, [identity]: [...list, backend.CloudScope.createFrom({ id, label: id, detail: 'added by hand' })] }
    }
    setScopes(identity, [...(chosenScopes.value[identity] ?? []), id])
  }

  /** Starts listing the chosen scopes, or all of them; what came after them goes. */
  async function startDiscovery(): Promise<void> {
    const request = backend.CloudDiscoveryRequest.createFrom({
      provider: provider.value,
      identities: chosenIdentities.value
        .filter(id => allScopes.value[id] || (chosenScopes.value[id]?.length ?? 0) > 0)
        .map(id => ({
          identity: id, scopes: chosenScopes.value[id] ?? [], allScopes: !!allScopes.value[id], remember: !!remember.value[id],
        })),
    })
    const id = await run(() => StartCloudDiscovery(request))
    if (!id) return
    discoveryJobId.value = id
    discovery.value = null
    discoveryGone.value = false
    selected.value = []
    names.value = {}
    consent.value = []
    clearWrite()
    step.value = 'clusters'
  }

  /** Takes a snapshot of the discovery; clusters that can no longer be chosen leave the choice. */
  function setDiscovery(snapshot: backend.CloudJobSnapshot): void {
    discovery.value = snapshot
    const choosable = new Set(snapshot.clusters.filter(selectable).map(c => c.key))
    if (selected.value.some(key => !choosable.has(key))) selected.value = selected.value.filter(key => choosable.has(key))
  }

  /** Go no longer holds the discovery job: one that was running is over. */
  function discoveryLost(): void {
    discoveryGone.value = true
    if (discovery.value) discovery.value = endedSnapshot(discovery.value)
  }

  async function cancelIdentity(identity: string): Promise<void> {
    await run(() => CancelCloudJob(discoveryJobId.value, provider.value, identity))
  }

  async function retry(units: string[]): Promise<void> {
    await run(() => RetryCloudUnits(discoveryJobId.value, units))
  }

  /** Cancels what is still listed and goes on with the clusters found. */
  async function stopAndContinue(): Promise<void> {
    if (discoveryRunning.value) await run(() => CancelCloudJob(discoveryJobId.value, '', ''))
    step.value = 'write'
  }

  function setSelected(keys: string[]): void {
    selected.value = [...new Set(keys)]
  }

  /** Reads the ignored clusters again. The binding never refuses, so, unlike run(), it leaves a refusal on the page as it is. */
  async function loadIgnored(): Promise<void> {
    ignored.value = (await GetCloudIgnored().catch(() => null)) ?? ignored.value
  }

  /**
   * Ignores a cluster, or stops ignoring it: Go keeps it and marks the
   * clusters it holds; the discovery shown here is marked at once (it may be
   * one Go no longer holds), and an ignored cluster leaves the choice.
   */
  async function setIgnored(target: IgnoreTarget, on: boolean): Promise<void> {
    const key = ignoredKey(target.provider, target.id)
    if (ignoring.value.includes(key)) return
    ignoring.value = [...ignoring.value, key]
    try {
      const done = await run(async () => {
        if (on) await IgnoreCloudCluster(backend.CloudIgnoredCluster.createFrom({ ...target }))
        else await UnignoreCloudCluster(target.provider, target.id)
        return true
      })
      if (!done) return
      const same = (c: backend.CloudIgnoredCluster) => c.provider === target.provider && c.id === target.id
      const kept = backend.CloudIgnoredCluster.createFrom({ ...target })
      const at = ignored.value.findIndex(same)
      if (!on) ignored.value = ignored.value.filter(c => !same(c))
      else if (at < 0) ignored.value = [...ignored.value, kept]
      else ignored.value = ignored.value.map((c, i) => (i === at ? kept : c))
      if (discovery.value) discovery.value = withIgnored(discovery.value, target.provider, target.id, on)
      if (on) {
        const gone = new Set(clusters.value.filter(c => c.provider === target.provider && c.id === target.id).map(c => c.key))
        selected.value = selected.value.filter(k => !gone.has(k))
      }
    } finally {
      ignoring.value = ignoring.value.filter(k => k !== key)
    }
  }

  /** Whether the ignoring of a cluster is being changed. */
  function ignoringOf(provider: string, id: string): boolean {
    return ignoring.value.includes(ignoredKey(provider, id))
  }

  function setName(key: string, name: string): void {
    names.value = { ...names.value, [key]: name }
  }

  function setConsent(key: string, on: boolean): void {
    const rest = consent.value.filter(k => k !== key)
    consent.value = on ? [...rest, key] : rest
  }

  /** Sets the current cloud's name template for this run; keepNameTemplate keeps it for the next. */
  function setNameTemplate(template: string): void {
    nameTemplates.value = { ...nameTemplates.value, [provider.value]: template }
  }

  /**
   * Keeps the current cloud's template for the next runs — called once Go
   * took it, so a half-typed one is never kept. The default and an empty
   * one (Go reads it as the default) are kept as none.
   */
  function keepNameTemplate(): void {
    const saved = savedNameTemplates()
    const template = nameTemplates.value[provider.value] ?? ''
    if (template.trim() === '' || template === providerTerms(provider.value).nameTemplate) delete saved[provider.value]
    else saved[provider.value] = template
    localStorage.setItem(NAME_TEMPLATES_KEY, JSON.stringify(saved))
  }

  /** The write request of the current choice. */
  function writeRequest(hashes?: Record<string, string>): backend.CloudWriteRequest {
    const chosen: Record<string, string> = {}
    for (const key of selected.value) {
      const name = names.value[key]?.trim()
      if (name) chosen[key] = name
    }
    return backend.CloudWriteRequest.createFrom({
      jobId: discovery.value?.id ?? discoveryJobId.value,
      clusters: selected.value, names: chosen, nameTemplate: nameTemplate.value, target: target.value,
      consent: consent.value.filter(k => selected.value.includes(k)), hashes,
    })
  }

  /** What the write would do; the refusal is thrown as the caller decides. */
  function previewWrite(): Promise<backend.CloudWritePreview> {
    return PreviewCloudWrite(writeRequest())
  }

  /** Starts the write the preview showed; Go lets the discovery job go for it. */
  async function startWrite(preview: backend.CloudWritePreview): Promise<void> {
    const id = await run(() => WriteCloudClusters(writeRequest(preview.hashes)))
    if (!id) return
    clearWrite()
    writeJobId.value = id
    if (discoveryJobId.value) discoveryLost()
    step.value = 'result'
  }

  function setWrite(snapshot: backend.CloudJobSnapshot): void {
    write.value = snapshot
  }

  /** Go no longer holds the write job: one that was running is over, its outcome unknown. */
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

  /** Takes the write's edit back. */
  async function undoWrite(): Promise<void> {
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

  /**
   * Back from the result to the discovery's clusters, to add more: the write
   * is closed (Go keeps the clusters), and those it wrote are marked added.
   */
  async function backToClusters(): Promise<void> {
    const result = write.value?.result
    if (discovery.value && result?.editId && !undone.value) {
      discovery.value = withAdded(discovery.value, (result.written ?? []).map(w => w.key))
    }
    if (writeJobId.value) await CloseCloudJob(writeJobId.value).catch(() => {})
    clearWrite()
    selected.value = []
    names.value = {}
    consent.value = []
    step.value = 'clusters'
  }

  /**
   * Takes up the job Go holds when the store knows none (the page was
   * reloaded): a discovery goes on at its clusters, a write at its result. A
   * sync's jobs are the sync's (cloudSyncStore).
   */
  async function adoptActiveJob(): Promise<void> {
    if (discoveryJobId.value || writeJobId.value) return
    // The person may have moved on while Go answered: then nothing is taken up.
    const at = { step: step.value, provider: provider.value }
    const moved = () => !!discoveryJobId.value || !!writeJobId.value || step.value !== at.step || provider.value !== at.provider
    const id = await GetActiveCloudJob().catch(() => '')
    if (!id || moved()) return
    const snapshot = await GetCloudJob(id).catch(() => null)
    if (!snapshot || moved() || (snapshot.kind !== 'discover' && snapshot.kind !== 'write')) return
    provider.value = snapshot.provider
    if (snapshot.kind === 'write') {
      writeJobId.value = id
      setWrite(snapshot)
      step.value = 'result'
    } else {
      discoveryJobId.value = id
      setDiscovery(snapshot)
      step.value = 'clusters'
    }
  }

  async function forgetJobs(): Promise<void> {
    for (const id of [writeJobId.value, discoveryJobId.value]) {
      if (id) await CloseCloudJob(id).catch(() => {})
    }
    clearWrite()
    discoveryJobId.value = ''
    discovery.value = null
    discoveryGone.value = false
    selected.value = []
    names.value = {}
    consent.value = []
  }

  /** Starts over: the jobs go, the cloud's lists stay to be read again. */
  async function reset(): Promise<void> {
    await forgetJobs()
    provider.value = ''
    identities.value = []
    identityNotes.value = []
    chosenIdentities.value = []
    scopes.value = {}
    scopesErrors.value = {}
    chosenScopes.value = {}
    allScopes.value = {}
    remember.value = {}
    actionError.value = ''
    step.value = 'provider'
  }

  return {
    step, actionError, tools, toolsLoading, provider,
    identities, identityNotes, identitiesLoading, identitiesError, chosenIdentities, signingIn, signInErrors,
    scopes, scopesLoading, scopesErrors, chosenScopes, allScopes, remember, scopeCount, canList, ignored, connections,
    discoveryJobId, discovery, discoveryGone, discoveryRunning, clusters, selected,
    names, target, consent, nameTemplate, writeJobId, write, writeGone, writeRunning, undoing, undone, undoError,
    reachable, loadTools, chooseProvider, loadIdentities, setIdentity, signIn, cancelSignIn,
    loadScopes, openScopes, setScopes, setAllScopes, setRemember, addScope, startDiscovery, setDiscovery, discoveryLost, discoveryRetryable,
    connectionOf, loadConnections, setConnectionAll, removeConnection,
    cancelIdentity, retry, stopAndContinue, setSelected, loadIgnored, setIgnored, ignoringOf,
    setName, setConsent, setNameTemplate, keepNameTemplate,
    previewWrite, startWrite, setWrite, writeLost, undoWrite, backToClusters, adoptActiveJob, reset,
  }
})
