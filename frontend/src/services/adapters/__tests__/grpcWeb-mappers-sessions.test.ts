/**
 * grpcWeb-mappers-sessions.test.ts — Unit tests for the session log/event mapper.
 *
 * Covers the web half of the proto→frontend mapper-parity pair:
 * mapLogEntry must surface entry.fromPrevious so the gRPC-Web
 * deployment renders the per-line previous-instance marker (parity with the Go
 * mapLogEntry, observability.go).
 *
 * @see services/adapters/grpcWeb-mappers-sessions.ts
 */

import { describe, test, expect } from 'vitest'
import { create } from '@bufbuild/protobuf'
import { mapEventEntry, mapExecOutput, mapLogEntry, mapNamespaceScope, mapTopologyGraph } from '../grpcWeb-mappers-sessions'
import { TopologyAccessState, TopologyGraphSchema, TopologyRelation } from '@/gen/scout/v1/topology_pb.js'
import { ExitReason, type ExecOutput as ProtoExecOutput } from '@/gen/scout/v1/session_pb.js'
import { EventEntry_StreamEventType, type EventEntry as ProtoEventEntry, type LogEntry as ProtoLogEntry } from '@/gen/scout/v1/observability_pb.js'
import { NamespaceAccessState, type NamespaceScope as ProtoNamespaceScope } from '@/gen/scout/v1/auth_pb.js'

// Parity with the Go convertTopologyResponse (desktop/backend/topology.go)
test('topology graph mapper: who is let in, and that there is more', () => {
  const port = (name: string, state: TopologyAccessState, allowedFrom: string[] = []) => ({ port: name, state, allowedFrom })
  const graph = mapTopologyGraph(create(TopologyGraphSchema, {
    rootId: 'r', truncated: true,
    edges: [
      {
        id: 'e', relation: TopologyRelation.ALLOWED, access: {
          state: TopologyAccessState.LIMITED, varies: true, policies: ['deny'],
          ports: [
            port('80', TopologyAccessState.LIMITED, ['any pod in the cluster']), port('81', TopologyAccessState.CLOSED),
            port('82', TopologyAccessState.NO_PORT), port('83', TopologyAccessState.OPEN),
          ],
        },
      },
      { id: 'unlimited', relation: TopologyRelation.SELECTS },
    ],
  }))
  expect(graph.truncated).toBe(true)
  expect(graph.edges[0]).toMatchObject({
    relation: 'ALLOWED',
    access: {
      state: 'LIMITED', varies: true, policies: ['deny'],
      ports: [
        { port: '80', state: 'LIMITED', allowedFrom: ['any pod in the cluster'] }, { port: '81', state: 'CLOSED' },
        { port: '82', state: 'NO_PORT' }, { port: '83', state: 'OPEN' },
      ],
    },
  })
  expect(graph.edges[1].access).toBeUndefined()
})

// Parity with the Go mapExitReason (desktop/backend/session.go): a session
// Scout closed keeps its reason and why; an unknown reason reads as NORMAL.
test('exec exit mapper names a session Scout closed', () => {
  const exit = (reason: number, message: string) => mapExecOutput({
    output: { case: 'exit', value: { exitCode: 130, signal: '', reason, message } },
  } as unknown as ProtoExecOutput).exit
  expect(exit(ExitReason.SESSION_CLOSED, 'Session closed: the cluster was removed')).toEqual({
    exitCode: 130, signal: undefined, reason: 'SESSION_CLOSED', message: 'Session closed: the cluster was removed',
  })
  expect(exit(99, '')?.reason).toBe('NORMAL')
})

// Parity with the Go convertNamespaceScope (backend/namespace_scope.go)
test('namespace scope mapper keeps every field and names the states', () => {
  const out = mapNamespaceScope({
    limited: true, contextNamespace: 'team-a', truncated: false,
    namespaces: [
      { name: 'team-a', state: NamespaceAccessState.ACCESSIBLE, fromContext: true, hinted: false },
      { name: 'team-b', state: NamespaceAccessState.NO_ACCESS, fromContext: false, hinted: true },
      { name: 'gone', state: NamespaceAccessState.NOT_FOUND, fromContext: false, hinted: true },
      { name: 'slow', state: NamespaceAccessState.UNSPECIFIED, fromContext: false, hinted: true },
    ],
  } as unknown as ProtoNamespaceScope)
  expect(out).toEqual({
    limited: true, contextNamespace: 'team-a', truncated: false,
    namespaces: [
      { name: 'team-a', state: 'ACCESSIBLE', fromContext: true, hinted: false },
      { name: 'team-b', state: 'NO_ACCESS', fromContext: false, hinted: true },
      { name: 'gone', state: 'NOT_FOUND', fromContext: false, hinted: true },
      { name: 'slow', state: 'UNKNOWN', fromContext: false, hinted: true },
    ],
  })
})

test('event mapper preserves stream diagnostics for consumers', () => {
  for (const [proto, expected] of [
    [EventEntry_StreamEventType.EVENT, 'EVENT'],
    [EventEntry_StreamEventType.ERROR, 'ERROR'],
    [EventEntry_StreamEventType.RECONNECTED, 'RECONNECTED'],
    [EventEntry_StreamEventType.UNSPECIFIED, 'UNSPECIFIED'],
  ] as const) {
    expect(mapEventEntry({ streamEventType: proto } as ProtoEventEntry).streamEventType).toBe(expected)
  }
})

describe('mapLogEntry (sessions)', () => {
  test('preserves nanosecond precision for log replay cursors', () => {
    const out = mapLogEntry({
      message: 'line',
      timestamp: { seconds: 1_791_154_800n, nanos: 123_456_789 },
    } as ProtoLogEntry)
    expect(out.timestamp).toBe('2026-10-04T23:00:00.123456789Z')
    expect(mapLogEntry({
      message: 'near boundary',
      timestamp: { seconds: 1_791_154_800n, nanos: 999_999_999 },
    } as ProtoLogEntry).timestamp).toBe('2026-10-04T23:00:00.999999999Z')
  })

  test('surfaces fromPrevious from the proto entry', () => {
    const out = mapLogEntry({ message: 'x', fromPrevious: true } as ProtoLogEntry)
    expect(out.fromPrevious).toBe(true)
  })

  test('omits fromPrevious when the proto entry does not set it', () => {
    const out = mapLogEntry({ message: 'y', fromPrevious: false } as ProtoLogEntry)
    expect(out.fromPrevious).toBeUndefined()
  })

  // ── Augmented coverage: mapLogEntry is the changed unit; its
  // field-normalization branches (empty-string → undefined, enum maps,
  // stream default) gate whether the per-line marker and crashloop state
  // render correctly alongside fromPrevious. Exercise the full happy path
  // plus the empty-string coercion path that the previous-dump relies on.

  test('coerces empty-string optional fields to undefined (dedup/render normalization)', () => {
    const out = mapLogEntry({
      message: 'm',
      containerName: '',
      podName: '',
      namespace: '',
      nodeName: '',
      errorMessage: '',
    } as ProtoLogEntry)
    expect(out.containerName).toBeUndefined()
    expect(out.podName).toBeUndefined()
    expect(out.namespace).toBeUndefined()
    expect(out.nodeName).toBeUndefined()
    expect(out.errorMessage).toBeUndefined()
  })

  test('passes through populated identity fields and defaults stream to stdout', () => {
    const out = mapLogEntry({
      message: 'line',
      containerName: 'app',
      podName: 'pod-a',
      namespace: 'ns',
      nodeName: 'node-1',
      stream: '',
    } as ProtoLogEntry)
    expect(out.containerName).toBe('app')
    expect(out.podName).toBe('pod-a')
    expect(out.namespace).toBe('ns')
    expect(out.nodeName).toBe('node-1')
    expect(out.stream).toBe('stdout') // empty proto stream defaults to stdout
  })

  test('preserves an explicit stderr stream', () => {
    const out = mapLogEntry({ message: 'boom', stream: 'stderr' } as ProtoLogEntry)
    expect(out.stream).toBe('stderr')
  })

  test('maps eventType ordinals through mapLogEventType (RECONNECTED, CLOSED)', () => {
    expect(mapLogEntry({ message: 'a', eventType: 2 } as ProtoLogEntry).eventType).toBe('RECONNECTED')
    expect(mapLogEntry({ message: 'b', eventType: 3 } as ProtoLogEntry).eventType).toBe('CLOSED')
  })

  test('falls back to LOG for an out-of-range eventType ordinal', () => {
    expect(mapLogEntry({ message: 'c', eventType: 99 } as unknown as ProtoLogEntry).eventType).toBe('LOG')
  })

  test('maps errorCode ordinal to a named LogErrorCode and 0 to undefined', () => {
    expect(mapLogEntry({ message: 'd', errorCode: 6 } as ProtoLogEntry).errorCode).toBe('POD_NOT_FOUND')
    expect(mapLogEntry({ message: 'e', errorCode: 0 } as ProtoLogEntry).errorCode).toBeUndefined()
  })

  test('maps podPhase ordinal to a name and 0 to undefined', () => {
    expect(mapLogEntry({ message: 'f', podPhase: 2 } as ProtoLogEntry).podPhase).toBe('Running')
    expect(mapLogEntry({ message: 'g', podPhase: 0 } as ProtoLogEntry).podPhase).toBeUndefined()
  })

  test('surfaces reconnectAttempt and linesMissed when present', () => {
    const out = mapLogEntry({
      message: 'h',
      reconnectAttempt: 3,
      linesMissed: 42n,
    } as unknown as ProtoLogEntry)
    expect(out.reconnectAttempt).toBe(3)
    expect(out.linesMissed).toBe(42)
  })

  test('maps podLifecycle when present and omits it otherwise', () => {
    const withLifecycle = mapLogEntry({
      message: 'i',
      podLifecycle: { podName: 'p1', reason: 'ADDED', totalPods: 2 },
    } as unknown as ProtoLogEntry)
    expect(withLifecycle.podLifecycle).toEqual(
      expect.objectContaining({ podName: 'p1', reason: 'ADDED', totalPods: 2 }),
    )
    expect(mapLogEntry({ message: 'j' } as ProtoLogEntry).podLifecycle).toBeUndefined()
  })
})
