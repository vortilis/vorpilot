/**
 * cloudWizardStore.test.ts — the wizard's state over mocked bindings: the
 * default identity chosen first, the cloud's notes kept; an identity's default
 * scope chosen first unless scopes were chosen; a sign-in asks again what
 * failed for that identity (its projects, its discovery units) and for the
 * chosen ones its sign-in group shares, a cancelled one is no error;
 * a discovery asks for the identities with projects only and drops what came
 * after them; one with all its scopes is asked for with its chosen ones, and
 * counted by those found so far; an identity's connection gives its scopes
 * and flags when its scopes first come, and is remembered again; a connection
 * switched or forgotten is read again; a cancel names the cloud; ignoring a
 * cluster marks it for every identity at once and leaves it out of the
 * choice, once per click, a refusal changing nothing; a snapshot drops
 * chosen clusters that can no longer be chosen;
 * the write lets the discovery go, and going back marks what stayed written
 * (not what was undone); a job lost while it ran counts as ended, and one Go
 * holds is not taken up once the person moved on; a name template is kept per
 * cloud once kept (not the default, not an empty one) and sent with the write;
 * the write request trims names and keeps consent to chosen clusters; a
 * refusal's sentence is shown; another cloud starts over and closes the jobs.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { backend } from '../../../../wailsjs/go/models'
import { cluster, snapshot, unit } from './cloudFixture'

const calls = {
  GetCloudIdentities: vi.fn(),
  GetCloudScopes: vi.fn(),
  CloudSignIn: vi.fn(),
  RetryCloudUnits: vi.fn(),
  StartCloudDiscovery: vi.fn(),
  PreviewCloudWrite: vi.fn(),
  WriteCloudClusters: vi.fn(),
  CloseCloudJob: vi.fn(),
  UndoKubeconfigEdit: vi.fn(),
  GetCloudIgnored: vi.fn(),
  IgnoreCloudCluster: vi.fn(),
  UnignoreCloudCluster: vi.fn(),
  GetCloudConnections: vi.fn(),
  SetCloudConnection: vi.fn(),
  DeleteCloudConnection: vi.fn(),
  CancelCloudJob: vi.fn(),
}
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetCloudConnections: () => calls.GetCloudConnections(),
  SetCloudConnection: (c: unknown) => calls.SetCloudConnection(c),
  DeleteCloudConnection: (p: string, i: string) => calls.DeleteCloudConnection(p, i),
  GetCloudIgnored: () => calls.GetCloudIgnored(),
  IgnoreCloudCluster: (c: unknown) => calls.IgnoreCloudCluster(c),
  UnignoreCloudCluster: (p: string, id: string) => calls.UnignoreCloudCluster(p, id),
  GetActiveCloudJob: vi.fn(),
  GetCloudJob: vi.fn(),
  UndoKubeconfigEdit: (id: string) => calls.UndoKubeconfigEdit(id),
  GetCloudTools: vi.fn(),
  GetCloudIdentities: (p: string) => calls.GetCloudIdentities(p),
  GetCloudScopes: (p: string, i: string) => calls.GetCloudScopes(p, i),
  CloudSignIn: (p: string, i: string) => calls.CloudSignIn(p, i),
  CancelCloudSignIn: vi.fn(),
  RetryCloudUnits: (id: string, units: string[]) => calls.RetryCloudUnits(id, units),
  StartCloudDiscovery: (req: unknown) => calls.StartCloudDiscovery(req),
  CancelCloudJob: (id: string, p: string, i: string) => calls.CancelCloudJob(id, p, i),
  PreviewCloudWrite: (req: unknown) => calls.PreviewCloudWrite(req),
  WriteCloudClusters: (req: unknown) => calls.WriteCloudClusters(req),
  CloseCloudJob: (id: string) => calls.CloseCloudJob(id),
}))

const { useCloudWizardStore } = await import('../cloudWizardStore')

function deferredVoid() {
  let resolve!: () => void
  const promise = new Promise<void>((res) => { resolve = res })
  return { promise, resolve }
}

function identity(id: string, fields: Partial<backend.CloudIdentity> = {}): backend.CloudIdentity {
  return backend.CloudIdentity.createFrom({ id, label: id, signInGroup: '', default: false, kind: 'user', notes: [], ...fields })
}

describe('cloudWizardStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    for (const fn of Object.values(calls)) fn.mockReset()
    calls.CloseCloudJob.mockResolvedValue(undefined)
    calls.RetryCloudUnits.mockResolvedValue(undefined)
    calls.GetCloudConnections.mockResolvedValue([])
  })

  it('chooses the default identity first, and keeps the cloud\'s notes', async () => {
    calls.GetCloudIdentities.mockResolvedValue(backend.CloudIdentities.createFrom({
      identities: [identity('ann@example.com'), identity('bob@example.com', { default: true })],
      notes: ['keys without a profile'],
    }))
    const store = useCloudWizardStore()
    await store.chooseProvider('gcp')
    expect(store.step).toBe('identities')
    expect(store.chosenIdentities).toEqual(['bob@example.com'])
    expect(store.identityNotes).toEqual(['keys without a profile'])
    calls.GetCloudIdentities.mockRejectedValue(new Error('not-installed: the command is not installed'))
    await store.chooseProvider('aws')
    expect(store.identityNotes).toEqual([])
    calls.GetCloudIdentities.mockResolvedValue(backend.CloudIdentities.createFrom({ identities: [], notes: null }))
    await store.loadIdentities()
    expect(store.identityNotes).toEqual([])
  })

  it('chooses an identity\'s default scope when its scopes first come, not after the person chose or cleared them', async () => {
    const store = useCloudWizardStore()
    store.provider = 'aws'
    const regions = ['eu-central-1', 'us-east-1'].map(id => backend.CloudScope.createFrom({ id, label: id, detail: '', default: id === 'us-east-1' }))
    calls.GetCloudScopes.mockRejectedValueOnce(new Error('sign-in-required: sign in')).mockResolvedValue(regions)
    await store.loadScopes('prod')
    await store.loadScopes('prod')
    expect(store.chosenScopes.prod).toEqual(['us-east-1'])
    store.setScopes('prod', ['eu-central-1'])
    await store.loadScopes('prod')
    expect(store.chosenScopes.prod).toEqual(['eu-central-1'])
    store.setScopes('prod', [])
    await store.loadScopes('prod')
    expect(store.chosenScopes.prod).toEqual([])
  })

  it('asks again what failed for every chosen identity one sign-in serves', async () => {
    const store = useCloudWizardStore()
    store.provider = 'aws'
    store.identities = [
      identity('corp-admin', { signInGroup: 'SSO session corp' }),
      identity('corp-dev', { signInGroup: 'SSO session corp' }),
      identity('other', { signInGroup: 'SSO session other' }),
      identity('keys', { kind: 'service' }),
    ]
    store.chosenIdentities = ['corp-admin', 'corp-dev', 'other', 'keys']
    store.scopesErrors = {
      'corp-dev': { code: 'sign-in-required', message: 'sign in' },
      other: { code: 'sign-in-required', message: 'sign in' },
    }
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({
      units: [
        unit({ id: 'a', stage: 'sign-in', identity: 'corp-admin', state: 'failed', class: 'sign-in-required' }),
        unit({ id: 'd', stage: 'sign-in', identity: 'corp-dev', state: 'failed', class: 'sign-in-required' }),
        unit({ id: 'o', stage: 'sign-in', identity: 'other', state: 'failed', class: 'sign-in-required' }),
        unit({ id: 'k', stage: 'sign-in', identity: 'keys', state: 'failed' }),
      ],
    }))
    calls.CloudSignIn.mockResolvedValue(undefined)
    calls.GetCloudScopes.mockResolvedValue([])
    await store.signIn('corp-admin')
    expect(calls.GetCloudScopes.mock.calls).toEqual([['aws', 'corp-dev']])
    expect(calls.RetryCloudUnits).toHaveBeenCalledWith('j1', ['a', 'd'])
  })

  it('asks again what failed for an identity once it signed in', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.scopesErrors = { 'ann@example.com': { code: 'sign-in-required', message: 'sign in' } }
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({
      units: [
        unit({ id: 's1', stage: 'sign-in', state: 'failed', class: 'sign-in-required' }),
        unit({ id: 's2', stage: 'sign-in', identity: 'bob@example.com', state: 'failed' }),
      ],
    }))
    calls.CloudSignIn.mockResolvedValue(undefined)
    calls.GetCloudScopes.mockResolvedValue([backend.CloudScope.createFrom({ id: 'demo-project', label: 'demo-project', detail: '' })])
    await store.signIn('ann@example.com')
    expect(store.scopes['ann@example.com'].map(s => s.id)).toEqual(['demo-project'])
    expect(store.scopesErrors['ann@example.com']).toBeUndefined()
    expect(calls.RetryCloudUnits).toHaveBeenCalledWith('j1', ['s1'])
    expect(store.signingIn).toBe('')
  })

  it('asks no unit again of a discovery cancelled whole or no longer held', async () => {
    const store = useCloudWizardStore()
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ state: 'cancelled', units: [unit({ id: 's1', stage: 'sign-in', state: 'cancelled' })] }))
    calls.CloudSignIn.mockResolvedValue(undefined)
    await store.signIn('ann@example.com')
    store.setDiscovery(snapshot({ state: 'done', units: [unit({ id: 's1', stage: 'sign-in', state: 'failed' })] }))
    store.discoveryLost()
    await store.signIn('ann@example.com')
    expect(calls.RetryCloudUnits).not.toHaveBeenCalled()
  })

  it('lets the discovery go when the write starts, and marks what stayed written on the way back', async () => {
    const store = useCloudWizardStore()
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a' }), cluster({ key: 'b' })] }))
    store.setSelected(['a'])
    calls.WriteCloudClusters.mockResolvedValue('w1')
    await store.startWrite(backend.CloudWritePreview.createFrom({ hashes: {}, entries: [] }))
    expect([store.discoveryGone, store.writeJobId, store.step]).toEqual([true, 'w1', 'result'])
    expect(store.reachable('write')).toBe(true)
    store.setWrite(snapshot({ id: 'w1', kind: 'write', state: 'running' }))
    expect(store.reachable('write')).toBe(false)
    store.setWrite(snapshot({
      id: 'w1', kind: 'write', state: 'done', sourceJobId: 'j1',
      result: backend.CloudWriteResult.createFrom({ editId: 'e1', file: '/f', written: [{ key: 'a', name: 'n' }], needsRestart: false, notSelected: false, error: '' }),
    }))
    await store.backToClusters()
    expect(calls.CloseCloudJob).toHaveBeenCalledWith('w1')
    expect(store.clusters.map(c => `${c.key}:${c.added}`)).toEqual(['a:marker', 'b:'])
    expect([store.step, store.writeJobId]).toEqual(['clusters', ''])
  })

  it('leaves what an undone write wrote choosable', async () => {
    const store = useCloudWizardStore()
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a' })] }))
    store.writeJobId = 'w1'
    store.setWrite(snapshot({
      id: 'w1', kind: 'write', state: 'done', sourceJobId: 'j1',
      result: backend.CloudWriteResult.createFrom({ editId: 'e1', file: '/f', written: [{ key: 'a', name: 'n' }], needsRestart: false, notSelected: false, error: '' }),
    }))
    calls.UndoKubeconfigEdit.mockResolvedValue(undefined)
    await store.undoWrite()
    expect(calls.UndoKubeconfigEdit).toHaveBeenCalledWith('e1')
    expect(store.undone).toBe(true)
    await store.backToClusters()
    expect(store.clusters[0].added).toBe('')
    expect(store.undone).toBe(false)
  })

  it('ends a write Go lost while it ran', () => {
    const store = useCloudWizardStore()
    store.writeJobId = 'w1'
    store.setWrite(snapshot({ id: 'w1', kind: 'write', state: 'running', units: [unit({ id: 'c1', stage: 'credentials', state: 'running' })] }))
    store.writeLost()
    expect(store.writeRunning).toBe(false)
    expect(store.write?.units[0].state).toBe('cancelled')
  })

  it('does not call a cancelled sign-in an error', async () => {
    const store = useCloudWizardStore()
    calls.CloudSignIn.mockRejectedValue(new Error('cancelled: cancelled'))
    await store.signIn('ann@example.com')
    expect(store.signInErrors['ann@example.com']).toBe('')
    calls.CloudSignIn.mockRejectedValue(new Error('failed: the browser said no'))
    await store.signIn('ann@example.com')
    expect(store.signInErrors['ann@example.com']).toBe('the browser said no')
  })

  it('lists the identities with projects and drops what came after them', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.chosenIdentities = ['ann@example.com', 'bob@example.com']
    store.setScopes('ann@example.com', ['p1', 'p2', 'p1'])
    store.selected = ['old']
    store.writeJobId = 'w0'
    calls.StartCloudDiscovery.mockResolvedValue('j2')
    await store.startDiscovery()
    const request = calls.StartCloudDiscovery.mock.calls[0][0] as backend.CloudDiscoveryRequest
    expect(request.identities).toEqual([{ identity: 'ann@example.com', scopes: ['p1', 'p2'], allScopes: false, remember: false }])
    expect([store.discoveryJobId, store.step, store.writeJobId]).toEqual(['j2', 'clusters', ''])
    expect(store.selected).toEqual([])
  })

  it('lists all of an identity\'s scopes, its chosen ones along, and counts those found so far', async () => {
    const store = useCloudWizardStore()
    store.provider = 'aws'
    store.chosenIdentities = ['prod', 'dev']
    expect(store.canList).toBe(false)
    store.scopes = {
      prod: ['eu-central-1', 'us-east-1', 'eu-west-3'].map(id => backend.CloudScope.createFrom({ id, label: id, detail: '' })),
    }
    store.setScopes('prod', ['eu-west-3'])
    store.setAllScopes('dev', true)
    expect([store.canList, store.scopeCount]).toEqual([true, 1])
    store.setAllScopes('prod', true)
    expect(store.scopeCount).toBe(3)
    calls.StartCloudDiscovery.mockResolvedValue('j2')
    await store.startDiscovery()
    const request = calls.StartCloudDiscovery.mock.calls[0][0] as backend.CloudDiscoveryRequest
    expect(request.identities).toEqual([
      { identity: 'prod', scopes: ['eu-west-3'], allScopes: true, remember: false },
      { identity: 'dev', scopes: [], allScopes: true, remember: false },
    ])
    await store.chooseProvider('gcp')
    expect(store.allScopes).toEqual({})
  })

  it('takes an identity\'s connection when its scopes first come, remembers it again, and cancels by cloud', async () => {
    calls.GetCloudConnections.mockResolvedValue([
      backend.CloudConnection.createFrom({ provider: 'aws', identity: 'prod', allScopes: true, scopes: ['eu-west-3', 'me-south-9'] }),
      backend.CloudConnection.createFrom({ provider: 'gcp', identity: 'prod', allScopes: false, scopes: ['p1'] }),
    ])
    calls.GetCloudIdentities.mockResolvedValue(backend.CloudIdentities.createFrom({ identities: [identity('prod'), identity('dev')], notes: [] }))
    const regions = ['eu-west-3', 'us-east-1'].map(id => backend.CloudScope.createFrom({ id, label: id, detail: '', default: id === 'us-east-1' }))
    calls.GetCloudScopes.mockResolvedValue(regions)
    const store = useCloudWizardStore()
    await store.chooseProvider('aws')
    await store.loadScopes('prod')
    await store.loadScopes('dev')
    expect(store.chosenScopes.prod).toEqual(['eu-west-3', 'me-south-9'])
    expect([store.allScopes.prod, store.remember.prod]).toEqual([true, true])
    expect(store.scopes.prod.map(s => s.id)).toEqual(['eu-west-3', 'us-east-1', 'me-south-9'])
    expect([store.chosenScopes.dev, store.remember.dev]).toEqual([['us-east-1'], undefined])
    store.chosenIdentities = ['prod', 'dev']
    calls.StartCloudDiscovery.mockResolvedValue('j1')
    await store.startDiscovery()
    const request = calls.StartCloudDiscovery.mock.calls[0][0] as backend.CloudDiscoveryRequest
    expect(request.identities.map(i => [i.identity, i.remember])).toEqual([['prod', true], ['dev', false]])
    calls.CancelCloudJob.mockResolvedValue(undefined)
    await store.cancelIdentity('prod')
    expect(calls.CancelCloudJob).toHaveBeenCalledWith('j1', 'aws', 'prod')
  })

  it('leaves a sync and its write to the sync page', async () => {
    const getActive = (await import('../../../../wailsjs/go/backend/ScoutBackend')).GetActiveCloudJob as unknown as ReturnType<typeof vi.fn>
    const getJob = (await import('../../../../wailsjs/go/backend/ScoutBackend')).GetCloudJob as unknown as ReturnType<typeof vi.fn>
    for (const kind of ['sync', 'sync-write']) {
      setActivePinia(createPinia())
      getActive.mockResolvedValue('j1')
      getJob.mockResolvedValue(snapshot({ id: 'j1', kind, provider: '' }))
      const store = useCloudWizardStore()
      await store.adoptActiveJob()
      expect([store.discoveryJobId, store.writeJobId, store.step]).toEqual(['', '', 'provider'])
    }
  })

  it('switches a connection to all its scopes and forgets one, reading them again', async () => {
    const store = useCloudWizardStore()
    const connection = backend.CloudConnection.createFrom({ provider: 'aws', identity: 'prod', allScopes: false, scopes: ['eu-west-3'] })
    calls.SetCloudConnection.mockResolvedValue(undefined)
    calls.DeleteCloudConnection.mockResolvedValue(undefined)
    await store.setConnectionAll(connection, true)
    expect(calls.SetCloudConnection.mock.calls[0][0]).toMatchObject({ provider: 'aws', identity: 'prod', allScopes: true, scopes: ['eu-west-3'] })
    await store.removeConnection(connection)
    expect(calls.DeleteCloudConnection).toHaveBeenCalledWith('aws', 'prod')
    expect(calls.GetCloudConnections).toHaveBeenCalledTimes(2)
  })

  it('ignores a cluster for every identity, marks the discovery at once and leaves it out of the choice', async () => {
    const store = useCloudWizardStore()
    calls.GetCloudIgnored.mockResolvedValue([backend.CloudIgnoredCluster.createFrom({ provider: 'gcp', id: 'other', name: 'other', region: 'r' })])
    await store.loadIgnored()
    const id = 'projects/demo/locations/europe-west1/clusters/main'
    store.setDiscovery(snapshot({
      clusters: [cluster({ key: 'a', id }), cluster({ key: 'b', id, identity: 'bob@example.com' }), cluster({ key: 'c', id: 'x' })],
    }))
    store.setSelected(['a', 'c'])
    const pending = deferredVoid()
    calls.IgnoreCloudCluster.mockReturnValue(pending.promise)
    const first = store.setIgnored(store.clusters[0], true)
    expect(store.ignoringOf('gcp', id)).toBe(true)
    await store.setIgnored(store.clusters[0], true) // a second click while the first runs does nothing
    pending.resolve()
    await first
    expect(calls.IgnoreCloudCluster).toHaveBeenCalledTimes(1)
    expect(calls.IgnoreCloudCluster.mock.calls[0][0]).toEqual(backend.CloudIgnoredCluster.createFrom({ provider: 'gcp', id, name: 'main', region: 'europe-west1' }))
    expect(store.ignoringOf('gcp', id)).toBe(false)
    expect(store.clusters.map(c => c.ignored)).toEqual([true, true, false])
    expect(store.selected).toEqual(['c'])
    expect(store.ignored.map(c => c.id)).toEqual(['other', id])

    calls.UnignoreCloudCluster.mockRejectedValueOnce(new Error('failed: config.json is not writable'))
    await store.setIgnored(store.ignored[1], false)
    expect(store.actionError).toBe('config.json is not writable')
    expect(store.ignored).toHaveLength(2)
    calls.UnignoreCloudCluster.mockResolvedValue(undefined)
    await store.setIgnored(store.ignored[1], false)
    expect(calls.UnignoreCloudCluster).toHaveBeenLastCalledWith('gcp', id)
    expect(store.clusters.map(c => c.ignored)).toEqual([false, false, false])
    expect(store.ignored.map(c => c.id)).toEqual(['other'])
  })

  it('shows a refused discovery', async () => {
    const store = useCloudWizardStore()
    calls.StartCloudDiscovery.mockRejectedValue(new Error('job-running: another job is running'))
    await store.startDiscovery()
    expect(store.actionError).toBe('another job is running')
    expect(store.step).toBe('provider')
  })

  it('drops chosen clusters that can no longer be chosen', () => {
    const store = useCloudWizardStore()
    store.setSelected(['a', 'b'])
    store.setDiscovery(snapshot({ clusters: [cluster({ key: 'a', added: 'marker' }), cluster({ key: 'b', notReady: true })] }))
    expect(store.selected).toEqual(['a'])
  })

  it('asks for the preview with trimmed names and consent to chosen clusters only', async () => {
    const store = useCloudWizardStore()
    store.discoveryJobId = 'j1'
    store.setDiscovery(snapshot({ id: 'j1', state: 'done', clusters: [cluster({ key: 'a' }), cluster({ key: 'b' })] }))
    store.setSelected(['a'])
    store.setName('a', '  prod  ')
    store.setName('b', 'other')
    store.setConsent('a', true)
    store.setConsent('b', true)
    store.target = 'default'
    calls.PreviewCloudWrite.mockResolvedValue({})
    await store.previewWrite()
    const request = calls.PreviewCloudWrite.mock.calls[0][0] as backend.CloudWriteRequest
    expect(request).toMatchObject({ jobId: 'j1', clusters: ['a'], names: { a: 'prod' }, target: 'default', consent: ['a'] })
  })

  it('keeps a name template per cloud for the next runs once kept, and sends it', async () => {
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    expect(store.nameTemplate).toBe('{provider}-{project}-{region}-{name}')
    store.setNameTemplate('work-{name}')
    store.keepNameTemplate()
    store.setNameTemplate('work-{na') // typed on, never taken: not kept
    store.provider = 'other'
    expect(store.nameTemplate).toBe('{provider}-{account}-{region}-{name}')

    setActivePinia(createPinia())
    const next = useCloudWizardStore()
    next.provider = 'gcp'
    expect(next.nameTemplate).toBe('work-{name}')
    calls.PreviewCloudWrite.mockResolvedValue({})
    await next.previewWrite()
    expect((calls.PreviewCloudWrite.mock.calls[0][0] as backend.CloudWriteRequest).nameTemplate).toBe('work-{name}')

    for (const none of ['{provider}-{project}-{region}-{name}', '']) {
      next.setNameTemplate('work-{name}')
      next.keepNameTemplate()
      next.setNameTemplate(none)
      next.keepNameTemplate()
      expect(JSON.parse(localStorage.getItem('vorp:cloud-name-templates') ?? '{}')).toEqual({})
    }
  })

  it('takes up no job when the person moved on meanwhile', async () => {
    const { GetActiveCloudJob, GetCloudJob } = await import('../../../../wailsjs/go/backend/ScoutBackend')
    vi.mocked(GetActiveCloudJob).mockResolvedValue('j7')
    vi.mocked(GetCloudJob).mockResolvedValue(snapshot({ id: 'j7', provider: 'gcp' }))
    const store = useCloudWizardStore()
    const adopting = store.adoptActiveJob()
    store.provider = 'aws'
    store.step = 'identities'
    await adopting
    expect([store.provider, store.step, store.discoveryJobId]).toEqual(['aws', 'identities', ''])
  })

  it('starts over for another cloud and closes the jobs', async () => {
    calls.GetCloudIdentities.mockResolvedValue(backend.CloudIdentities.createFrom({ identities: [], notes: [] }))
    const store = useCloudWizardStore()
    store.provider = 'gcp'
    store.chosenIdentities = ['ann@example.com']
    store.discoveryJobId = 'j1'
    store.writeJobId = 'w1'
    await store.chooseProvider('aws')
    expect(calls.CloseCloudJob.mock.calls.map(c => c[0])).toEqual(['w1', 'j1'])
    expect([store.provider, store.discoveryJobId, store.chosenIdentities.length]).toEqual(['aws', '', 0])
  })

  it('tells which steps it can show', () => {
    const store = useCloudWizardStore()
    expect(store.reachable('identities')).toBe(false)
    store.provider = 'gcp'
    store.chosenIdentities = ['ann@example.com']
    expect(store.reachable('scopes')).toBe(true)
    expect(store.reachable('clusters')).toBe(false)
    store.setDiscovery(snapshot({ clusters: [cluster({ key: 'a' })] }))
    expect(store.reachable('write')).toBe(false)
    store.setSelected(['a'])
    expect(store.reachable('write')).toBe(true)
    expect(store.reachable('result')).toBe(false)
  })
})
