/**
 * Tests for lib/topologyEdges.ts: what is written on an edge, and that nothing
 * is lost when the edges of a group are drawn as one.
 */
import { describe, expect, test } from 'vitest'
import type { TopologyAccess, TopologyEdge } from '@/services/adapters/types'
import { drawnEdges, edgeNote, notePlaces, pointOfCurve } from '../topologyEdges'

const edge = (source: string, target: string, access?: TopologyAccess): TopologyEdge => ({
  id: `${source}->${target}:selects`, source, target, relation: 'SELECTS', style: 'DASHED', isBlocked: access?.state === 'CLOSED', access,
})
const allowed = (source: string, target: string, ports: string[] = []): TopologyEdge => ({
  ...edge(source, target, ports.length > 0
    ? { state: 'LIMITED', varies: false, policies: [], ports: ports.map((port) => ({ port, state: 'OPEN', allowedFrom: [] })) }
    : undefined),
  id: `${source}->${target}:allowed`, relation: 'ALLOWED',
})
const access = (state: TopologyAccess['state'], ports: TopologyAccess['ports'], varies = false): TopologyAccess =>
  ({ state, ports, varies, policies: ['deny', 'web'] })
const closed = access('CLOSED', [{ port: '80', state: 'CLOSED', allowedFrom: [] }])
const limited = access('LIMITED', [{ port: '80', state: 'LIMITED', allowedFrom: ['pods app=a', 'pods app=b'] }])

describe('edgeNote', () => {
  test('nothing limits it, or nothing was checked: no note', () => {
    expect(edgeNote(edge('s', 'w'))).toBeUndefined()
    expect(edgeNote(edge('s', 'w', access('OPEN', [])))).toBeUndefined()
  })

  test('closed', () => {
    expect(edgeNote(edge('Service/ns/s', 'Deployment/ns/w', closed))).toEqual({
      tone: 'closed', lines: ['No traffic allowed'],
      title: 'Service s → Deployment w\nNo traffic allowed\nPolicies: deny, web',
    })
  })

  test('closed by these policies, with others that may open it: not red', () => {
    const note = edgeNote({ ...edge('Service/ns/s', 'Deployment/ns/w', closed), isBlocked: false })
    expect(note?.tone).toBe('limited')
    expect(note?.lines).toEqual(['No NetworkPolicy lets anyone in', 'Other policies were not checked'])
  })

  test('a workload that is let in: a permission, on these ports', () => {
    expect(edgeNote(allowed('Deployment/ns/front', 'Service/ns/s'))).toEqual({
      tone: 'allowed', lines: ['allowed'], title: 'Network policies let Deployment front in to Service s',
    })
    expect(edgeNote(allowed('Deployment/ns/front', 'Service/ns/s', ['80', '443']))).toMatchObject({
      lines: ['allowed: 80, 443'], title: 'Network policies let Deployment front in to Service s, port 80, 443',
    })
  })

  test('the same answer for every port: who, without the ports', () => {
    const both = access('LIMITED', ['80', '443'].map((port) => ({ port, state: 'LIMITED' as const, allowedFrom: ['pods app=a'] })))
    expect(edgeNote(edge('s', 'w', both))?.lines).toEqual(['Allowed from:', 'pods app=a'])
    expect(edgeNote(edge('s', 'w', limited))?.lines).toEqual(['Allowed from:', 'pods app=a', 'pods app=b'])
  })

  test('ports that differ are named', () => {
    const ports = access('LIMITED', [
      { port: '80', state: 'OPEN', allowedFrom: [] },
      { port: '443', state: 'OPEN', allowedFrom: [] },
      { port: '9090', state: 'CLOSED', allowedFrom: [] },
      { port: '9091', state: 'NO_PORT', allowedFrom: [] },
    ])
    expect(edgeNote(edge('s', 'w', ports))?.lines).toEqual(['80, 443: anyone', '9090: no one', '9091: no pod has this port'])
  })

  test('a Service whose ports no pod has', () => {
    const nowhere = (...ports: string[]) => edgeNote(edge('Service/ns/s', 'Deployment/ns/w', {
      ...access('NO_PORT', ports.map((port) => ({ port, state: 'NO_PORT', allowedFrom: [] }))), policies: [],
    }))
    expect(nowhere('80')).toEqual({
      tone: 'limited', lines: ['Port 80 leads nowhere', 'None of its pods has the target port'],
      title: 'Service s → Deployment w\nPort 80 leads nowhere\nNone of its pods has the target port',
    })
    expect(nowhere('80', '443')?.lines[0]).toBe('Ports 80, 443 lead nowhere')
  })

  test('pods treated differently', () => {
    const some = access('LIMITED', [{ port: '80', state: 'LIMITED', allowedFrom: [] }], true)
    expect(edgeNote(edge('s', 'w', some))?.lines).toEqual(['Allowed from:', 'anyone, on some of the pods', 'Not the same for every pod'])
  })

  test('a long list goes on in the tooltip', () => {
    const many = access('LIMITED', [{ port: '80', state: 'LIMITED', allowedFrom: ['a', 'b', 'c', 'd', 'e'] }])
    const note = edgeNote(edge('Service/ns/s', 'Pod/ns/w', many))
    expect(note?.lines).toEqual(['Allowed from:', 'a', 'b', 'and 3 more'])
    expect(note?.title).toBe('Service s → Pod w\nAllowed from:\na\nb\nc\nd\ne\nPolicies: deny, web')
  })
})

describe('where the notes stand', () => {
  const place = (...edges: TopologyEdge[]) => {
    const places = notePlaces(drawnEdges(edges, new Map()).nodeEdges)
    return edges.map((e) => places.get(e.id))
  }

  test('away from the end the edges share', () => {
    expect(place(edge('s', 'w', limited))).toEqual([0.5])
    expect(place(edge('s1', 'w', limited), edge('s2', 'w', closed), edge('s3', 'w'))).toEqual([0.3, 0.3, undefined])
    expect(place(edge('s', 'w1', limited), edge('s', 'w2', limited))).toEqual([0.7, 0.7])
    expect(place(edge('s', 'w1', limited), edge('s', 'w2'))).toEqual([0.5, undefined])
  })

  test('two Services of the same two workloads: apart at every end', () => {
    expect(place(edge('s1', 'w1', limited), edge('s1', 'w2', limited), edge('s2', 'w1', limited), edge('s2', 'w2', limited)))
      .toEqual([0.25, 0.8, 0.8, 0.25])
  })

  test('a point of the curve', () => {
    const curve = 'M0,0 C0,-50 1e2,150 100,100'
    expect(pointOfCurve(curve, 0)).toEqual({ x: 0, y: 0 })
    expect(pointOfCurve(curve, 0.5)).toEqual({ x: 50, y: 50 })
    expect(pointOfCurve(curve, 1)).toEqual({ x: 100, y: 100 })
  })
})

describe('drawnEdges', () => {
  const groupOf = new Map([['s1', 'group-Service'], ['s2', 'group-Service'], ['s3', 'group-Service']])

  test('the edges of a group are one, and a closed one is not lost behind an open one', () => {
    const { groupEdges, nodeEdges } = drawnEdges(
      [edge('s1', 'w'), edge('s2', 'w', closed), edge('s3', 'w', limited), edge('x', 'w', limited)], groupOf)
    expect(groupEdges).toHaveLength(1)
    expect(groupEdges[0]).toMatchObject({
      id: 'group-Service->w', source: 'group-Service', target: 'w',
      note: { tone: 'closed', lines: ['1 closed, 1 limited of 3'] },
    })
    expect(nodeEdges.map((e) => [e.id, e.note?.tone])).toEqual([['x->w:selects', 'limited']])
  })

  test('which of them is closed is in the tooltip', () => {
    const group = new Map(['a', 'b'].map((name) => [`Service/ns/${name}`, 'group-Service']))
    const { groupEdges } = drawnEdges([edge('Service/ns/a', 'w'), edge('Service/ns/b', 'w', closed)], group)
    expect(groupEdges[0].note?.title).toContain('Service b → ')
  })

  test('a group of workloads that are let in', () => {
    const { groupEdges } = drawnEdges([allowed('s1', 'Service/ns/w'), allowed('s2', 'Service/ns/w', ['80'])], groupOf)
    expect(groupEdges[0].note).toMatchObject({ tone: 'allowed', lines: ['allowed'] })
    expect(groupEdges[0].note?.title.split('\n')).toHaveLength(2)
  })

  test('one edge to a group keeps its own words; without notes there is none', () => {
    expect(drawnEdges([edge('s1', 'w', closed)], groupOf).groupEdges[0].note?.lines).toEqual(['No traffic allowed'])
    expect(drawnEdges([edge('s1', 'w'), edge('s2', 'w')], groupOf).groupEdges[0].note).toBeUndefined()
  })
})
