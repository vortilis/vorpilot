/**
 * cloudModel.test.ts — the wizard's pure rules: a refusal's class; a job's
 * snapshot kept by its events (older ones dropped, records replaced whole,
 * applying one twice changes nothing); progress by identity (the sign-in
 * check, the list of all scopes, scopes without the API folded, failures to
 * retry) and by stage, named in the cloud's words; the time left and the
 * time a listing takes; a cluster's marks, whether it can be chosen and
 * whether "choose all" takes it; a cluster ignored for every identity.
 */
import { describe, expect, it } from 'vitest'
import { backend } from '../../../../wailsjs/go/models'
import {
  applyJobEvent, chosenByAll, cloudIdentityLists, clusterMarks, endedSnapshot, formatEstimate, identityProgress, listingTime, markLabel,
  parseCloudError, providerPart, providerTerms, retryableUnits, selectable, stageLabel, stageProgress, withAdded, withIgnored,
  type CloudJobEvent,
} from '../cloudModel'
import { cluster, snapshot, unit } from './cloudFixture'

function event(fields: Partial<CloudJobEvent>): CloudJobEvent {
  return { seq: 1, state: 'running', units: null, clusters: null, result: null, estimateMs: -1, ...fields }
}

describe('parseCloudError', () => {
  it('reads the class and the sentence', () => {
    expect(parseCloudError(new Error('sign-in-required: sign in again'))).toEqual({ code: 'sign-in-required', message: 'sign in again' })
    expect(parseCloudError('no-job: gone')).toEqual({ code: 'no-job', message: 'gone' })
  })

  it('keeps an unexpected error whole', () => {
    expect(parseCloudError(new Error('Something: odd'))).toEqual({ code: '', message: 'Something: odd' })
  })
})

describe('applyJobEvent', () => {
  const base = snapshot({
    seq: 3,
    units: [unit({ id: 'u1', state: 'running' }), unit({ id: 'u2' })],
    clusters: [cluster({ key: 'a', name: 'a' })],
  })

  it('drops an event not newer than the snapshot', () => {
    expect(applyJobEvent(base, event({ seq: 3, state: 'done' }))).toBe(base)
    expect(applyJobEvent(base, event({ seq: 2, state: 'done' }))).toBe(base)
  })

  it('replaces the units and clusters an event names and adds new ones', () => {
    const next = applyJobEvent(base, event({
      seq: 4, state: 'done', estimateMs: 0,
      units: [unit({ id: 'u1', state: 'done' })],
      clusters: [cluster({ key: 'a', name: 'a', version: '1.34' }), cluster({ key: 'b', name: 'b' })],
    }))
    expect(next.seq).toBe(4)
    expect(next.state).toBe('done')
    expect(next.units.map(u => `${u.id}:${u.state}`)).toEqual(['u1:done', 'u2:pending'])
    expect(next.clusters.map(c => `${c.key}:${c.version}`)).toEqual(['a:1.34', 'b:1.33'])
    expect(base.units[0].state).toBe('running')
  })

  it('changes nothing applied twice', () => {
    const e = event({ seq: 4, clusters: [cluster({ key: 'b' })] })
    const once = applyJobEvent(base, e)
    expect(applyJobEvent(once, e)).toBe(once)
  })

  it('keeps the result when an event carries none', () => {
    const result = backend.CloudWriteResult.createFrom({ editId: 'e1', file: '/f', written: [], needsRestart: false, notSelected: false, error: '' })
    const withResult = applyJobEvent(base, event({ seq: 4, result }))
    expect(applyJobEvent(withResult, event({ seq: 5 })).result?.editId).toBe('e1')
  })

  it('keeps a sync\'s finding while it is over, and drops it when it runs again', () => {
    const diff = backend.CloudSyncDiff.createFrom({ new: ['n'], gone: [], changed: [], notChecked: [], inSync: 1 })
    const ended = applyJobEvent(base, event({ seq: 4, state: 'done', sync: diff }))
    expect(applyJobEvent(ended, event({ seq: 5, state: 'done' })).sync?.inSync).toBe(1)
    expect(applyJobEvent(ended, event({ seq: 5, state: 'running' })).sync).toBeUndefined()
  })
})

describe('endedSnapshot and withAdded', () => {
  it('ends a running snapshot with its open units, and leaves an ended one', () => {
    const running = snapshot({ state: 'running', units: [unit({ id: 'a', state: 'done' }), unit({ id: 'b', state: 'pending' })] })
    const ended = endedSnapshot(running)
    expect(ended.state).toBe('cancelled')
    expect(ended.units.map(u => u.state)).toEqual(['done', 'cancelled'])
    const done = snapshot({ state: 'done' })
    expect(endedSnapshot(done)).toBe(done)
  })

  it('marks the clusters of keys added', () => {
    const s = snapshot({ clusters: [cluster({ key: 'a' }), cluster({ key: 'b', added: 'server' })] })
    expect(withAdded(s, ['b']).clusters.map(c => c.added)).toEqual(['', 'marker'])
    expect(withAdded(s, ['x'])).toBe(s)
  })
})

describe('identityProgress', () => {
  it('groups by identity: the check, scopes done of all, the API off folded, failures', () => {
    const rows = identityProgress(snapshot({
      units: [
        unit({ id: 's1', stage: 'sign-in', state: 'done' }),
        unit({ id: 'c1', scope: 'p1', state: 'done' }),
        unit({ id: 'c2', scope: 'p2', state: 'skipped', class: 'api-disabled' }),
        unit({ id: 'c3', scope: 'p3', state: 'failed', class: 'access-denied', message: 'denied' }),
        unit({ id: 'c4', scope: 'p4', state: 'running' }),
        unit({ id: 's2', stage: 'sign-in', identity: 'bob@example.com', state: 'failed', class: 'sign-in-required' }),
        unit({ id: 'c5', identity: 'bob@example.com', scope: 'p1', state: 'skipped', class: 'sign-in-required' }),
      ],
    }))
    expect(rows.map(r => r.identity)).toEqual(['ann@example.com', 'bob@example.com'])
    const [ann, bob] = rows
    expect([ann.finished, ann.total, ann.running]).toEqual([3, 4, 1])
    expect(ann.apiDisabled.map(u => u.scope)).toEqual(['p2'])
    expect(ann.failures.map(u => u.id)).toEqual(['c3'])
    expect(bob.signIn?.state).toBe('failed')
    expect(bob.failures.map(u => u.id)).toEqual(['s2'])
    expect(bob.skipped).toBe(1)
  })

  it('keeps the list of all scopes apart from the scopes, and retries it when it failed', () => {
    const [ann] = identityProgress(snapshot({
      units: [
        unit({ id: 's1', stage: 'sign-in', state: 'done' }),
        unit({ id: 'l1', stage: 'scopes', state: 'failed', message: 'denied' }),
        unit({ id: 'c1', scope: 'p1', state: 'done' }),
      ],
    }))
    expect(ann.scopeList?.id).toBe('l1')
    expect([ann.finished, ann.total]).toEqual([1, 1])
    expect(ann.failures.map(u => u.id)).toEqual(['l1'])
  })

  it('is empty without a snapshot', () => {
    expect(identityProgress(null)).toEqual([])
  })

  it('counts a sync\'s lists only as scopes, its confirmations among failures, its identity lists apart', () => {
    const s = snapshot({
      units: [
        unit({ id: 'i1', provider: 'aws', stage: 'identities', identity: '', state: 'failed' }),
        unit({ id: 'c1', provider: 'aws', stage: 'clusters', identity: 'prod', scope: 'r1', state: 'done' }),
        unit({ id: 'k1', provider: 'aws', stage: 'confirm', identity: 'prod', scope: 'r1', state: 'failed' }),
        unit({ id: 'c2', provider: 'gcp', stage: 'clusters', identity: 'ann@example.com', scope: 'p1', state: 'done' }),
      ],
    })
    const rows = identityProgress(providerPart(s, 'aws'))
    expect(rows.map(r => [r.identity, r.finished, r.total, r.failures.map(u => u.id)])).toEqual([['prod', 1, 1, ['k1']]])
    expect(cloudIdentityLists(s).get('aws')?.id).toBe('i1')
  })
})

describe('stageLabel', () => {
  it('names the list of scopes in the cloud\'s words', () => {
    expect(stageLabel('scopes', providerTerms('aws'))).toBe('Region lists')
    expect(stageLabel('scopes', providerTerms('gcp'))).toBe('Project lists')
    expect(stageLabel('clusters', providerTerms('aws'))).toBe('Cluster lists')
    expect(stageLabel('unknown', providerTerms('aws'))).toBe('unknown')
  })
})

describe('stageProgress and retryableUnits', () => {
  const s = snapshot({
    units: [
      unit({ id: 's1', stage: 'sign-in', state: 'done' }),
      unit({ id: 'c1', state: 'failed' }),
      unit({ id: 'c2', state: 'cancelled' }),
      unit({ id: 'c3', state: 'pending' }),
    ],
  })

  it('counts each stage, in order', () => {
    expect(stageProgress(s)).toEqual([
      { stage: 'sign-in', ended: 1, total: 1 },
      { stage: 'clusters', ended: 2, total: 3 },
    ])
  })

  it('lists the failed and cancelled units', () => {
    expect(retryableUnits(s)).toEqual(['c1', 'c2'])
  })
})

describe('times', () => {
  it('formats the time left', () => {
    expect(formatEstimate(-1)).toBe('')
    expect(formatEstimate(0)).toBe('')
    expect(formatEstimate(400)).toBe('about 1 s left')
    expect(formatEstimate(12_400)).toBe('about 12 s left')
    expect(formatEstimate(150_000)).toBe('about 3 min left')
  })

  it('tells how long a listing takes', () => {
    expect(listingTime(24)).toBe('about 10 s')
    expect(listingTime(1)).toBe('about 1 s')
    expect(listingTime(1000)).toBe('about 7 min')
  })
})

describe('cluster marks', () => {
  it('marks what the files hold, a private endpoint and a cluster not ready', () => {
    expect(clusterMarks(cluster({}))).toEqual([])
    expect(clusterMarks(cluster({ added: 'marker' }))).toEqual(['added'])
    expect(clusterMarks(cluster({ added: 'server', privateOnly: true }))).toEqual(['same-address', 'private'])
    expect(clusterMarks(cluster({ notReady: true }))).toEqual(['not-ready'])
    expect(clusterMarks(cluster({ ignored: true, added: 'marker' }))).toEqual(['ignored', 'added'])
  })

  it('marks a cluster whose entry needs a newer CLI with the version, and lets it not be chosen', () => {
    const old = cluster({ needsNewerTool: 'gcloud 496.0.0' })
    expect(clusterMarks(old)).toEqual(['newer-tool'])
    expect(markLabel(old, 'newer-tool')).toBe('needs gcloud 496.0.0')
    expect(markLabel(old, 'private')).toBe('private endpoint only')
    expect(selectable(old)).toBe(false)
    expect(chosenByAll(old)).toBe(false)
  })

  it('lets a ready cluster be chosen, and "choose all" leave one added before or ignored', () => {
    expect(selectable(cluster({}))).toBe(true)
    expect(selectable(cluster({ added: 'server', privateOnly: true }))).toBe(true)
    expect(selectable(cluster({ added: 'marker' }))).toBe(true)
    expect(selectable(cluster({ ignored: true }))).toBe(true)
    expect(selectable(cluster({ notReady: true }))).toBe(false)
    expect(chosenByAll(cluster({ added: 'server' }))).toBe(true)
    expect(chosenByAll(cluster({ added: 'marker' }))).toBe(false)
    expect(chosenByAll(cluster({ ignored: true }))).toBe(false)
    expect(chosenByAll(cluster({ notReady: true }))).toBe(false)
  })

  it('marks a cluster ignored for every identity that listed it, and leaves the snapshot alone when nothing changes', () => {
    const s = snapshot({
      clusters: [cluster({ key: 'a' }), cluster({ key: 'b', identity: 'bob@example.com' }), cluster({ key: 'c', id: 'other' })],
    })
    const id = s.clusters[0].id
    const marked = withIgnored(s, 'gcp', id, true)
    expect(marked.clusters.map(c => c.ignored)).toEqual([true, true, false])
    expect(withIgnored(marked, 'gcp', id, true)).toBe(marked)
    expect(withIgnored(s, 'aws', id, true)).toBe(s)
    expect(withIgnored(marked, 'gcp', id, false).clusters.map(c => c.ignored)).toEqual([false, false, false])
  })
})

describe('providerTerms', () => {
  it('names Google Cloud projects and checks their ids', () => {
    const gcp = providerTerms('gcp')
    expect(gcp.scopes).toBe('Projects')
    expect(gcp.scopeId.test('demo-project')).toBe(true)
    expect(gcp.scopeId.test('example.com:demo-project')).toBe(true)
    expect(gcp.scopeId.test('--impersonate')).toBe(false)
    expect(gcp.scopeId.test('Demo')).toBe(false)
  })

  it('falls back to generic words', () => {
    expect(providerTerms('other').identities).toBe('Identities')
  })
})
