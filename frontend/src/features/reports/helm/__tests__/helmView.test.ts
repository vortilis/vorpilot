/**
 * helmView.test.ts — the Helm report's pure helpers: status tones, which
 * revisions get a failure explanation, the table filter and its options, the
 * resources grouped by subchart, the objects of a manifest, and the age and
 * duration texts.
 */
import { describe, expect, it } from 'vitest'
import type { HelmHook, HelmReleaseSummary, HelmResource } from '@/services/adapters/types-helm'
import {
  ARTIFACT_HUB_GROUP, artifactHubSourceRef, defaultChartVersion, distinctStatuses, groupSearchResults, durationText, filterReleases, groupBySubchart, helmStatusTone, hookFailed, isPending,
  lastGoodRevision, manifestObjects, needsFailureReason, parseValuesYaml, permissionGapText, shortAge, subchartValueChanges,
} from '../helmView'
import type { HelmChartSourceVersions, HelmSubchart } from '@/services/adapters/types-helm'

describe('manifestObjects', () => {
  it('lists each document\'s kind, name and namespace, skipping what does not parse', () => {
    const manifest = '---\n# Source: web/templates/cm.yaml\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n---\nkind: Role\nmetadata: {name: r, namespace: ops}\n---\n: : broken\n'
    expect(manifestObjects(manifest)).toEqual([
      { kind: 'ConfigMap', name: 'a', namespace: '' },
      { kind: 'Role', name: 'r', namespace: 'ops' },
    ])
  })
})

describe('groupSearchResults', () => {
  const r = (name: string, source: string, artifactHubRepository = '') => ({
    source, name, version: '1', appVersion: '', description: '', deprecated: false,
    artifactHubRepository, repositoryUrl: '', signed: false, official: false, verifiedPublisher: false,
  })
  it('groups by source, the sources by name and Artifact Hub last, keeping the ranking', () => {
    const groups = groupSearchResults([r('nginx', 'zeta'), r('nginx', '', 'bitnami'), r('nginx', 'internal'), r('nginx-proxy', 'zeta'), r('nginx', '', 'other')])
    expect(groups.map(g => [g.key, g.artifactHub, g.results.map(x => x.name + '@' + (x.source || x.artifactHubRepository))])).toEqual([
      ['internal', false, ['nginx@internal']],
      ['zeta', false, ['nginx@zeta', 'nginx-proxy@zeta']],
      [ARTIFACT_HUB_GROUP, true, ['nginx@bitnami', 'nginx@other']],
    ])
    expect(groupSearchResults([])).toEqual([])
  })
})

describe('artifactHubSourceRef', () => {
  it('takes the registry repository of an oci archive, else the catalog repository', () => {
    expect(artifactHubSourceRef('bitnami', 'https://charts.bitnami.com/bitnami', 'oci://registry-1.docker.io/bitnamicharts/nginx:18.1.0'))
      .toEqual({ name: 'bitnami', kind: 'oci', url: 'oci://registry-1.docker.io/bitnamicharts' })
    expect(artifactHubSourceRef('jetstack', 'https://charts.jetstack.io', 'https://charts.jetstack.io/charts/cert-manager-v1.15.0.tgz'))
      .toEqual({ name: 'jetstack', kind: 'http', url: 'https://charts.jetstack.io' })
    expect(artifactHubSourceRef('r', 'oci://ghcr.io/org/charts', '')).toEqual({ name: 'r', kind: 'oci', url: 'oci://ghcr.io/org/charts' })
    expect(artifactHubSourceRef('r', '', '')).toBeNull()
  })
})

describe('defaultChartVersion / permissionGapText', () => {
  const v = (version: string, newer = false) => ({ version, appVersion: '', changelog: '', newer })
  const holders: HelmChartSourceVersions[] = [
    { source: 'a', error: '', versions: [v('1.0.0')] },
    { source: 'b', error: '', versions: [v('2.0.0-rc.1'), v('1.4.0', true), v('1.0.0')] },
  ]
  it('starts on the asked version, else the newest newer one, else the first', () => {
    expect(defaultChartVersion(holders, { source: 'a', version: '1.0.0' })).toEqual({ source: 'a', version: '1.0.0' })
    expect(defaultChartVersion(holders, { source: 'a', version: '9.9.9' })).toEqual({ source: 'b', version: '1.4.0' })
    expect(defaultChartVersion(holders.slice(0, 1))).toEqual({ source: 'a', version: '1.0.0' })
    expect(defaultChartVersion([])).toEqual({ source: '', version: '' })
  })
  it('writes a missing permission', () => {
    expect(permissionGapText({ verb: 'patch', group: 'apps', resource: 'deployments', namespace: 'web' })).toBe('patch deployments.apps in web')
    expect(permissionGapText({ verb: 'create', group: '', resource: 'namespaces', namespace: '' })).toBe('create namespaces (cluster-wide)')
  })
})

function sub(name: string, valuesKey: string, condition = '', tags: string[] = []): HelmSubchart {
  return { name, alias: valuesKey === name ? '' : valuesKey, version: '1', repository: '', condition, tags, enabled: !!valuesKey, valuesKey, defaultValuesYaml: '', userValuesYaml: '' }
}

describe('parseValuesYaml / subchartValueChanges', () => {
  it('parses a mapping and refuses the rest', () => {
    expect(parseValuesYaml('')).toEqual({ values: {} })
    expect(parseValuesYaml('a: 1')).toEqual({ values: { a: 1 } })
    expect('error' in parseValuesYaml('- a')).toBe(true)
    expect('error' in parseValuesYaml('a: [')).toBe(true)
  })

  it('names the subchart keys and condition paths that change', () => {
    const subs = [sub('sub', 'one', 'one.enabled,global.one.enabled', ['monitoring']), sub('redis', '')]
    const previous = { one: { greeting: 'hello' }, message: 'a' }
    expect(subchartValueChanges(subs, previous, { one: { greeting: 'hello' }, message: 'b' })).toEqual([])
    expect(subchartValueChanges(subs, previous, { message: 'a' })).toEqual(['one'])
    expect(subchartValueChanges(subs, previous, { ...previous, redis: { enabled: true } })).toEqual(['redis'])
    expect(subchartValueChanges(subs, previous, { ...previous, global: { one: { enabled: false } } })).toEqual(['global.one.enabled'])
    expect(subchartValueChanges(subs, previous, { ...previous, tags: { monitoring: false } })).toEqual(['tags.monitoring'])
  })
})

function row(name: string, namespace: string, status: string, chart = 'nginx'): HelmReleaseSummary {
  return { name, namespace, status, chart, revision: 1, chartVersion: '1.0.0', appVersion: '1', updated: '', description: '' }
}

function resource(kind: string, name: string, subchart = ''): HelmResource {
  return { apiVersion: 'v1', kind, name, namespace: 'apps', source: '', subchart, resourceType: '' }
}

describe('isPending / lastGoodRevision', () => {
  it('finds the newest earlier deployed revision', () => {
    const revs = [5, 4, 3, 2].map(n => ({ ...row('web', 'apps', 'failed'), revision: n }))
    revs[0].status = 'pending-upgrade'
    revs[1].status = 'failed'
    revs[2].status = 'superseded'
    expect(isPending(revs[0].status)).toBe(true)
    expect(isPending('deployed')).toBe(false)
    expect(lastGoodRevision(revs, 5)).toBe(3)
    expect(lastGoodRevision(revs.slice(0, 2), 5)).toBe(0)
  })
})

describe('helmStatusTone / needsFailureReason', () => {
  it('maps the statuses', () => {
    expect(helmStatusTone('deployed')).toBe('ok')
    expect(helmStatusTone('failed')).toBe('error')
    expect(helmStatusTone('pending-upgrade')).toBe('progress')
    expect(helmStatusTone('uninstalling')).toBe('progress')
    expect(helmStatusTone('superseded')).toBe('muted')
  })

  it('explains failed and pending revisions only', () => {
    expect(needsFailureReason('failed')).toBe(true)
    expect(needsFailureReason('pending-install')).toBe(true)
    expect(needsFailureReason('deployed')).toBe(false)
  })

  it('tells a failed hook', () => {
    const hook = { lastRun: { phase: 'Failed', started: '', completed: '' } } as HelmHook
    expect(hookFailed(hook)).toBe(true)
    expect(hookFailed({ ...hook, lastRun: { ...hook.lastRun, phase: 'Succeeded' } })).toBe(false)
  })
})

describe('filterReleases / distinctStatuses', () => {
  const rows = [row('web', 'apps', 'deployed'), row('db', 'data', 'failed', 'postgresql'), row('cache', 'apps', 'deployed', 'redis')]

  it('filters by status and by a search of name, chart and namespace', () => {
    expect(filterReleases(rows, { search: '', status: 'failed' }).map(r => r.name)).toEqual(['db'])
    expect(filterReleases(rows, { search: 'POSTGRES', status: '' }).map(r => r.name)).toEqual(['db'])
    expect(filterReleases(rows, { search: 'data', status: '' }).map(r => r.name)).toEqual(['db'])
    expect(filterReleases(rows, { search: 'apps', status: 'deployed' }).map(r => r.name)).toEqual(['web', 'cache'])
  })

  it('offers the distinct statuses sorted', () => {
    expect(distinctStatuses(rows)).toEqual(['deployed', 'failed'])
  })
})

describe('groupBySubchart', () => {
  it('puts the chart first and the subcharts by name', () => {
    const groups = groupBySubchart([
      resource('Service', 'b', 'redis'), resource('Deployment', 'web'), resource('ConfigMap', 'm', 'metrics'), resource('Service', 'web'),
    ])
    expect(groups.map(g => g.subchart)).toEqual(['', 'metrics', 'redis'])
    expect(groups[0].resources.map(r => r.name)).toEqual(['web', 'web'])
  })
})

describe('shortAge / durationText', () => {
  const now = Date.parse('2026-11-25T12:00:00Z')
  it('shortens ages', () => {
    expect(shortAge('', now)).toBe('')
    expect(shortAge('2026-11-25T11:59:30Z', now)).toBe('30s')
    expect(shortAge('2026-11-25T11:00:00Z', now)).toBe('1h')
    expect(shortAge('2026-11-22T12:00:00Z', now)).toBe('3d')
  })
  it('writes durations', () => {
    expect(durationText(42)).toBe('42s')
    expect(durationText(725)).toBe('12m 5s')
    expect(durationText(7380)).toBe('2h 3m')
  })
})
