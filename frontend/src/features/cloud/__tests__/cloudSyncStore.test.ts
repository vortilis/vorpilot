/**
 * cloudSyncStore.test.ts — a sync's state over mocked bindings: when the
 * finding comes the changed entries are chosen and nothing else, again after
 * a retry; the write request carries the choice, the kept name templates and
 * consent for chosen clusters only; ignoring a new cluster leaves the choice;
 * a sign-in runs again what failed for that identity of that cloud, unless the
 * sync was cancelled whole, and a cancelled sign-in says nothing; the write
 * lets the sync go but keeps its finding; a job Go holds is taken up by kind.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { backend } from '../../../../wailsjs/go/models'
import { cluster, snapshot, unit } from './cloudFixture'

const calls = {
  StartCloudSync: vi.fn(),
  PreviewCloudSync: vi.fn(),
  WriteCloudSync: vi.fn(),
  IgnoreCloudCluster: vi.fn(),
  CloudSignIn: vi.fn(),
  CancelCloudSignIn: vi.fn(),
  RetryCloudUnits: vi.fn(),
  GetActiveCloudJob: vi.fn(),
  GetCloudJob: vi.fn(),
}
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  StartCloudSync: () => calls.StartCloudSync(),
  PreviewCloudSync: (req: unknown) => calls.PreviewCloudSync(req),
  WriteCloudSync: (req: unknown) => calls.WriteCloudSync(req),
  IgnoreCloudCluster: (c: unknown) => calls.IgnoreCloudCluster(c),
  CloudSignIn: (p: string, i: string) => calls.CloudSignIn(p, i),
  CancelCloudSignIn: () => calls.CancelCloudSignIn(),
  RetryCloudUnits: (id: string, units: string[]) => calls.RetryCloudUnits(id, units),
  GetActiveCloudJob: () => calls.GetActiveCloudJob(),
  GetCloudJob: (id: string) => calls.GetCloudJob(id),
  CancelCloudJob: vi.fn(),
  CloseCloudJob: vi.fn().mockResolvedValue(undefined),
  UndoKubeconfigEdit: vi.fn(),
}))

const { useCloudSyncStore } = await import('../cloudSyncStore')

function entry(key: string, fields: Partial<backend.CloudSyncEntry> = {}): backend.CloudSyncEntry {
  return backend.CloudSyncEntry.createFrom({
    key, provider: 'aws', identity: 'prod', scope: 'eu-west-3', region: 'eu-west-3', clusterId: key, name: key,
    contexts: [key], files: ['/home/u/.kube/config'], server: 'https://old', newServer: '', caChanged: false, reason: '', ...fields,
  })
}

function found(fields: Partial<backend.CloudSyncDiff> = {}): backend.CloudSyncDiff {
  return backend.CloudSyncDiff.createFrom({ new: [], gone: [], changed: [], notChecked: [], inSync: 0, ...fields })
}

function syncSnapshot(fields: Partial<backend.CloudJobSnapshot> = {}): backend.CloudJobSnapshot {
  return snapshot({ id: 's1', kind: 'sync', provider: '', state: 'done', ...fields })
}

describe('cloudSyncStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    for (const fn of Object.values(calls)) fn.mockReset()
  })

  it('chooses the changed entries when the finding comes, and again after a retry', () => {
    const store = useCloudSyncStore()
    const diff = found({ changed: [entry('c1'), entry('c2')], gone: [entry('g1')], new: ['n1'] })
    store.setSnapshot(syncSnapshot({ state: 'running' }))
    store.setSnapshot(syncSnapshot({ sync: diff }))
    expect(store.chosen).toEqual({ add: [], replace: ['c1', 'c2'], delete: [] })
    store.setChosen('replace', 'c1', false)
    store.setChosen('delete', 'g1', true)
    store.setSnapshot(syncSnapshot({ sync: diff, seq: 2 }))
    expect(store.chosen).toEqual({ add: [], replace: ['c2'], delete: ['g1'] }) // the same finding: the choice stays
    store.setSnapshot(syncSnapshot({ state: 'running', seq: 3 }))
    store.setSnapshot(syncSnapshot({ sync: found({ changed: [entry('c3')] }), seq: 4 }))
    expect(store.chosen).toEqual({ add: [], replace: ['c3'], delete: [] })
  })

  it('asks with the choice, the kept templates and consent for chosen clusters only', async () => {
    localStorage.setItem('vorp:cloud-name-templates', JSON.stringify({ aws: '{name}-aws' }))
    const store = useCloudSyncStore()
    store.setSnapshot(syncSnapshot({ sync: found({ new: ['n1', 'n2'] }) }))
    store.setChosen('add', 'n1', true)
    store.setConsent('n1', true)
    store.setConsent('n2', true)
    store.target = 'default'
    calls.PreviewCloudSync.mockResolvedValue(backend.CloudSyncPreview.createFrom({ hashes: { a: 'h' } }))
    await store.preview()
    expect(calls.PreviewCloudSync.mock.calls[0][0]).toMatchObject({
      jobId: 's1', add: ['n1'], replace: [], delete: [], nameTemplates: { aws: '{name}-aws' }, target: 'default', consent: ['n1'],
    })
  })

  it('ignores a new cluster: it is offered no more and leaves the choice', async () => {
    const store = useCloudSyncStore()
    const c = cluster({ key: 'n1', provider: 'aws', id: 'arn:n1', name: 'n1' })
    store.setSnapshot(syncSnapshot({ clusters: [c], sync: found({ new: ['n1'] }) }))
    store.setChosen('add', 'n1', true)
    expect(store.newClusters.map(x => x.key)).toEqual(['n1'])
    calls.IgnoreCloudCluster.mockResolvedValue(undefined)
    await store.ignore(c)
    expect(calls.IgnoreCloudCluster.mock.calls[0][0]).toMatchObject({ provider: 'aws', id: 'arn:n1', name: 'n1' })
    expect(store.newClusters).toEqual([])
    expect(store.chosen.add).toEqual([])
  })

  it('runs again, after a sign-in, what failed for that identity of that cloud only', async () => {
    const store = useCloudSyncStore()
    store.jobId = 's1'
    store.setSnapshot(syncSnapshot({
      units: [
        unit({ id: 'a', provider: 'aws', stage: 'sign-in', identity: 'prod', state: 'failed' }),
        unit({ id: 'b', provider: 'gcp', stage: 'sign-in', identity: 'prod', state: 'failed' }),
        unit({ id: 'c', provider: 'aws', stage: 'clusters', identity: 'prod', state: 'cancelled' }),
      ],
    }))
    calls.CloudSignIn.mockResolvedValue(undefined)
    calls.RetryCloudUnits.mockResolvedValue(undefined)
    await store.signIn('aws', 'prod')
    expect(calls.CloudSignIn).toHaveBeenCalledWith('aws', 'prod')
    expect(calls.RetryCloudUnits).toHaveBeenCalledWith('s1', ['a', 'c'])
  })

  it('runs nothing again after a sign-in when the sync was cancelled whole meanwhile', async () => {
    const store = useCloudSyncStore()
    store.jobId = 's1'
    store.setSnapshot(syncSnapshot({
      state: 'cancelled',
      units: [unit({ id: 'a', provider: 'aws', stage: 'sign-in', identity: 'prod', state: 'failed' })],
    }))
    calls.CloudSignIn.mockResolvedValue(undefined)
    await store.signIn('aws', 'prod')
    expect(calls.RetryCloudUnits).not.toHaveBeenCalled()
    expect(store.actionError).toBe('')
  })

  it('cancels a running sign-in only, and says nothing of the cancel', async () => {
    const store = useCloudSyncStore()
    await store.cancelSignIn()
    expect(calls.CancelCloudSignIn).not.toHaveBeenCalled()
    let refuse: (error: Error) => void = () => {}
    calls.CloudSignIn.mockReturnValue(new Promise((_, reject) => { refuse = reject }))
    const signingIn = store.signIn('aws', 'prod')
    expect(store.signingIn).toBe('aws\nprod')
    calls.CancelCloudSignIn.mockImplementation(() => {
      refuse(new Error('cancelled: cancelled'))
      return Promise.resolve()
    })
    await store.cancelSignIn()
    await signingIn
    expect(calls.CancelCloudSignIn).toHaveBeenCalledOnce()
    expect([store.signingIn, store.actionError]).toEqual(['', ''])
  })

  it('lets the sync go for its write and keeps what it found', async () => {
    const store = useCloudSyncStore()
    store.jobId = 's1'
    store.setSnapshot(syncSnapshot({ sync: found({ changed: [entry('c1')] }) }))
    calls.WriteCloudSync.mockResolvedValue('w1')
    await store.startWrite(backend.CloudSyncPreview.createFrom({ hashes: { a: 'h' } }))
    expect(calls.WriteCloudSync.mock.calls[0][0]).toMatchObject({ replace: ['c1'], hashes: { a: 'h' } })
    expect([store.writeJobId, store.gone, store.found?.changed.length]).toEqual(['w1', true, 1])
  })

  it('takes up a sync or its write that Go holds, not the wizard\'s jobs', async () => {
    calls.GetActiveCloudJob.mockResolvedValue('j1')
    calls.GetCloudJob.mockResolvedValue(snapshot({ id: 'j1', kind: 'discover' }))
    let store = useCloudSyncStore()
    expect(await store.adoptActiveJob()).toBe(false)
    setActivePinia(createPinia())
    calls.GetCloudJob.mockResolvedValue(syncSnapshot({ id: 'j1', sync: found({ changed: [entry('c1')] }) }))
    store = useCloudSyncStore()
    expect(await store.adoptActiveJob()).toBe(true)
    expect([store.jobId, store.chosen.replace]).toEqual(['j1', ['c1']])
    setActivePinia(createPinia())
    calls.GetCloudJob.mockResolvedValue(syncSnapshot({ id: 'j1', kind: 'sync-write' }))
    store = useCloudSyncStore()
    expect(await store.adoptActiveJob()).toBe(true)
    expect([store.jobId, store.writeJobId]).toEqual(['', 'j1'])
  })
})
