/**
 * kubeconfigLayout.test.ts — the kubeconfig page's columns as data: contexts
 * grouped by user, cluster or file (shared groups by name, the rest under one
 * header, an overridden context after its winner), users and clusters placed
 * beside the first context using them (straight links for one-to-one), the
 * unused after; a collapsed group showing its header linked to its own user
 * and hiding what only its contexts use; bus lanes kept apart; the rows a
 * hover or selection lights; search keeping a match with what it links to; a
 * file filter keeping a file's definitions and their links, and with search
 * only what both keep.
 */
import { describe, expect, it } from 'vitest'
import {
  GROUP_HEIGHT, OTHER_GROUP_ID, ROW_HEIGHT, buildLayout, fileFilterIds, intersectVisible, laneX, linkPath,
  missingId, relatedIds, visibleIds, type GroupBy, type KubeconfigLayout,
} from '../kubeconfigLayout'
import { FIRST, SECOND, kubeconfigFixture } from './kubeconfigFixture'

const ids = (rows: { id: string }[]) => rows.map(r => r.id)

function layoutBy(groupBy: GroupBy, collapsed: string[] = [], query = ''): KubeconfigLayout {
  const view = kubeconfigFixture()
  return buildLayout(view, visibleIds(view, query), { groupBy, collapsed: new Set(collapsed) })
}

function rowOf(rows: { id: string; y: number; top: number }[], id: string) {
  const row = rows.find(r => r.id === id)
  if (!row) throw new Error(`no row ${id}`)
  return row
}

const OIDC_GROUP = 'group:user:1:oidc'

describe('buildLayout grouped by user', () => {
  const layout = layoutBy('user')

  it('puts a shared user\'s contexts under its header, the rest under one header', () => {
    expect(ids(layout.contexts)).toEqual([
      OIDC_GROUP, 'context:1:prod', 'context:1:twice', 'context:2:twice',
      OTHER_GROUP_ID, 'context:2:anon', 'context:2:stage',
    ])
    expect(layout.contexts[0]).toMatchObject({ kind: 'group', name: 'oidc', count: 2, height: GROUP_HEIGHT })
    expect(layout.contexts[3]).toMatchObject({ shadowed: true, winnerId: 'context:1:twice' })
    expect(layout.members.get(OIDC_GROUP)).toEqual(['context:1:prod', 'context:1:twice'])
  })

  it('places a user beside the first context using it', () => {
    expect(rowOf(layout.users, 'user:1:oidc').y).toBe(rowOf(layout.contexts, 'context:1:prod').y)
    expect(rowOf(layout.users, missingId('user', 'ghost')).y).toBe(rowOf(layout.contexts, 'context:2:stage').y)
  })

  it('places clusters beside their contexts, overridden after the winner, unused last', () => {
    expect(ids(layout.clusters)).toEqual(['cluster:1:prod', 'cluster:2:prod', 'cluster:2:stage', 'cluster:1:stage-old'])
    expect(rowOf(layout.clusters, 'cluster:1:prod').y).toBe(rowOf(layout.contexts, 'context:1:prod').y)
    expect(rowOf(layout.clusters, 'cluster:2:stage').y).toBe(rowOf(layout.contexts, 'context:2:anon').y)
    const unused = layout.clusters[3]
    expect(unused.unused).toBe(true)
    expect(unused.top).toBe(rowOf(layout.clusters, 'cluster:2:stage').top + ROW_HEIGHT)
  })

  it('never lets rows overlap', () => {
    for (const column of [layout.users, layout.contexts, layout.clusters]) {
      column.slice(1).forEach((row, i) => expect(row.top).toBeGreaterThanOrEqual(column[i].top + column[i].height))
    }
  })

  it('links one-to-one straight across and one-to-many by a bus from the shared row', () => {
    const first = layout.userEdges.find(e => e.contextId === 'context:1:prod')!
    const second = layout.userEdges.find(e => e.contextId === 'context:1:twice')!
    expect(first.contextY).toBe(first.targetY)
    expect(second.targetY).toBe(first.targetY)
    expect(second.contextY).toBeGreaterThan(second.targetY)
    expect(layout.userEdges.some(e => e.contextId === 'context:2:anon')).toBe(false)
    expect(layout.userEdges.find(e => e.contextId === 'context:2:stage')!.missing).toBe(true)
  })
})

describe('a collapsed group', () => {
  const layout = layoutBy('user', [OIDC_GROUP])

  it('shows its header only, linked to its own user', () => {
    expect(ids(layout.contexts)).toEqual([OIDC_GROUP, OTHER_GROUP_ID, 'context:2:anon', 'context:2:stage'])
    expect(layout.contexts[0].collapsed).toBe(true)
    const edge = layout.userEdges.find(e => e.contextId === OIDC_GROUP)!
    expect(edge.targetId).toBe('user:1:oidc')
    expect(edge.contextY).toBe(GROUP_HEIGHT / 2)
  })

  it('hides a cluster only its contexts use', () => {
    expect(ids(layout.clusters)).not.toContain('cluster:1:prod')
    expect(ids(layout.clusters)).not.toContain('cluster:2:prod')
    expect(ids(layout.clusters)).toContain('cluster:1:stage-old')
  })
})

describe('other groupings', () => {
  it('lists contexts by name without headers when not grouping', () => {
    expect(ids(layoutBy('none').contexts)).toEqual([
      'context:2:anon', 'context:1:prod', 'context:2:stage', 'context:1:twice', 'context:2:twice',
    ])
  })

  it('groups by file under the files\' labels', () => {
    const headers = layoutBy('file').contexts.filter(r => r.kind === 'group')
    expect(headers.map(h => [h.name, h.count])).toEqual([['config', 2], ['stage.yaml', 2]])
  })

  it('keeps overlapping buses on different lanes', () => {
    const layout = layoutBy('none')
    const prod = layout.clusterEdges.find(e => e.targetId === 'cluster:1:prod' && e.contextY !== e.targetY)!
    const stage = layout.clusterEdges.find(e => e.targetId === 'cluster:2:stage' && e.contextY !== e.targetY)!
    expect(prod.lane).not.toBe(stage.lane)
  })
})

describe('relatedIds', () => {
  const layout = layoutBy('user')

  it('lights a shared user with its contexts and their clusters', () => {
    expect([...relatedIds(layout, 'user:1:oidc')].sort()).toEqual([
      'cluster:1:prod', 'context:1:prod', 'context:1:twice', 'user:1:oidc',
    ])
  })

  it('lights a group header with its contexts and what they link to', () => {
    const lit = relatedIds(layout, OIDC_GROUP)
    expect(lit.has('context:1:prod')).toBe(true)
    expect(lit.has('user:1:oidc')).toBe(true)
    expect(lit.has('cluster:1:prod')).toBe(true)
  })

  it('lights an overridden row with the definition in effect', () => {
    expect(relatedIds(layout, 'cluster:2:prod').has('cluster:1:prod')).toBe(true)
  })
})

describe('visibleIds', () => {
  it('keeps everything for an empty query', () => {
    expect(visibleIds(kubeconfigFixture(), '  ')).toBeNull()
  })

  it('keeps a matching cluster with its contexts and their users', () => {
    const layout = layoutBy('user', [], 'PROD.example')
    expect(ids(layout.contexts).filter(id => id.startsWith('context:'))).toEqual(['context:1:prod', 'context:1:twice'])
    expect(ids(layout.users)).toEqual(['user:1:oidc'])
    expect(ids(layout.clusters)).not.toContain('cluster:2:stage')
  })
})

describe('fileFilterIds', () => {
  it('keeps everything with no file chosen', () => {
    expect(fileFilterIds(kubeconfigFixture(), new Set())).toBeNull()
  })

  it("keeps a file's definitions and what its contexts link to elsewhere", () => {
    const kept = fileFilterIds(kubeconfigFixture(), new Set([SECOND]))!
    expect(kept.has('context:2:stage')).toBe(true)
    expect(kept.has('context:2:twice')).toBe(true)
    expect(kept.has('cluster:2:stage')).toBe(true)
    expect(kept.has(missingId('user', 'ghost'))).toBe(true)
    expect(kept.has('context:1:prod')).toBe(false)
    expect(kept.has('user:1:oidc')).toBe(false)
  })

  it('keeps with a search only what both keep', () => {
    const view = kubeconfigFixture()
    const both = intersectVisible(visibleIds(view, 'stage'), fileFilterIds(view, new Set([FIRST])))!
    expect([...both].filter(id => id.startsWith('context:'))).toEqual([])
    expect(intersectVisible(null, null)).toBeNull()
    expect(intersectVisible(new Set(['a']), null)).toEqual(new Set(['a']))
  })
})

describe('linkPath', () => {
  it('runs straight across for one height and as an elbow on its lane otherwise', () => {
    expect(linkPath(24, 24, 3)).toBe('M0,24 H100')
    expect(linkPath(24, 72)).toBe('M0,24 H50 V72 H100')
    expect(linkPath(24, 72, 1)).toBe(`M0,24 H${laneX(1)} V72 H100`)
  })

  it('spreads lanes around the middle within the gutter', () => {
    expect([0, 1, 2, 3, 4].map(laneX)).toEqual([50, 38, 62, 26, 74])
    expect(laneX(40)).toBeLessThanOrEqual(92)
  })
})
