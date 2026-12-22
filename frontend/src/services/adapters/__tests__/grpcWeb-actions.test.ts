/**
 * grpcWeb-actions.test.ts — parity + PatchResource contract.
 *
 * Locks the enum maps both directions, the PatchResourceResponse shape
 * ({ object, resourceVersion } only), and the conflicts[] mapping from
 * both the aggregate response and per-document results.
 */
import { describe, it, expect, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import type { ActionService } from '@/gen/scout/v1/action_pb'
import { mapApplyMode, mapPatchType, patchResource, applyManifest, executeBulkAction } from '../grpcWeb-actions'
import type { BulkActionUpdate } from '../types'

describe('grpcWeb-actions executeBulkAction stream end', () => {
  it('a stream that fails says so in a last update, as the Wails adapter does', async () => {
    const fakeClient = {
      // Fails before its first update
      executeBulkAction: async function* () {
        throw new Error('[unavailable] delete stopped: dial timeout')
      },
    } as unknown as Client<typeof ActionService>
    const updates: BulkActionUpdate[] = []
    executeBulkAction(fakeClient, new Set(), {
      clusterId: 'c1',
      actionType: 'DELETE',
      resources: [{ namespace: 'ns', resourceType: 'pods', name: 'p1' }],
    }, (u) => updates.push(u))

    await vi.waitFor(() => expect(updates).toHaveLength(1))
    expect(updates[0]).toMatchObject({
      completed: true,
      success: false,
      error: '[unavailable] delete stopped: dial timeout',
    })
  })

  it('a cancelled stream sends nothing more', async () => {
    let started!: () => void
    const running = new Promise<void>((r) => { started = r })
    const fakeClient = {
      executeBulkAction: async function* (_req: unknown, opts: { signal: AbortSignal }) {
        started()
        await new Promise((_, reject) => opts.signal.addEventListener('abort', () => reject(new Error('aborted'))))
        yield undefined as never
      },
    } as unknown as Client<typeof ActionService>
    const updates: BulkActionUpdate[] = []
    const cancel = executeBulkAction(fakeClient, new Set(), {
      clusterId: 'c1',
      actionType: 'DELETE',
      resources: [{ namespace: 'ns', resourceType: 'pods', name: 'p1' }],
    }, (u) => updates.push(u))
    await running
    cancel()
    await new Promise((r) => setTimeout(r, 0))
    expect(updates).toEqual([])
  })
})

describe('grpcWeb-actions enum maps', () => {
  it('mapApplyMode maps UPDATE↔enum and SERVER_SIDE_APPLY↔enum both directions', () => {
    expect(mapApplyMode('UPDATE')).toBe(1)
    expect(mapApplyMode('SERVER_SIDE_APPLY')).toBe(0)
    expect(mapApplyMode(undefined)).toBe(0) // default
  })

  it('mapApplyMode maps CREATE and throws on an unknown mode instead of SSA', () => {
    expect(mapApplyMode('CREATE')).toBe(2)
    expect(mapApplyMode('')).toBe(0) // '' is SSA, as on the Wails path
    expect(() => mapApplyMode('create')).toThrow(/Unknown apply mode/)
  })

  it('mapPatchType maps MERGE↔0 and JSON↔1', () => {
    expect(mapPatchType('MERGE')).toBe(0)
    expect(mapPatchType('JSON')).toBe(1)
  })
})

describe('grpcWeb-actions patchResource', () => {
  it('forwards request and returns { object, resourceVersion } only', async () => {
    const fakeClient = {
      patchResource: vi
        .fn()
        .mockResolvedValue({ object: { spec: { replicas: 3 } }, resourceVersion: '42' }),
    } as unknown as Client<typeof ActionService>

    const res = await patchResource(fakeClient, {
      clusterId: 'c',
      namespace: 'n',
      resourceType: 'deployments',
      name: 'd',
      patchType: 'MERGE',
      patch: '{"spec":{"replicas":3}}',
    })

    // Exactly object + resourceVersion, no success/errorMessage.
    expect(Object.keys(res).sort()).toEqual(['object', 'resourceVersion'])
    expect(res.resourceVersion).toBe('42')

    // Request forwards identity + enum patchType + encoded bytes.
    const sent = (fakeClient.patchResource as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(sent.resource).toEqual({
      clusterId: 'c',
      namespace: 'n',
      resourceType: 'deployments',
      name: 'd',
    })
    expect(sent.patchType).toBe(0) // MERGE
    expect(new TextDecoder().decode(sent.patch)).toBe('{"spec":{"replicas":3}}')
  })
})

describe('grpcWeb-actions applyManifest conflicts mapping', () => {
  it('maps response.conflicts[] into FieldConflict[] (aggregate + per-doc)', async () => {
    const conflict = { fieldPath: 'spec.replicas', manager: 'hpa' }
    const fakeClient = {
      applyManifest: vi.fn().mockResolvedValue({
        status: 1, // FAILED
        errorMessage: 'conflict',
        results: [
          {
            documentIndex: 0,
            apiVersion: 'apps/v1',
            kind: 'Deployment',
            name: 'web',
            namespace: 'default',
            status: 1,
            action: 0,
            conflicts: [conflict],
          },
        ],
        total: 1,
        successful: 0,
        failed: 1,
        unchanged: 0,
        conflicts: [conflict],
      }),
    } as unknown as Client<typeof ActionService>

    const res = await applyManifest(fakeClient, { clusterId: 'c', manifest: 'm' })
    expect(res.conflicts).toEqual([conflict])
    expect(res.results?.[0].conflicts).toEqual([conflict])
  })
})

describe('grpcWeb-actions applyManifest reason mapping', () => {
  const doc = (name: string, reason: string) => ({
    documentIndex: 0,
    apiVersion: 'v1',
    kind: 'Pod',
    name,
    namespace: 'default',
    status: 1, // FAILED
    errorMessage: 'denied',
    action: 0,
    conflicts: [],
    reason,
  })

  it('maps the Kubernetes reason per document; proto3 "" (no status) → undefined', async () => {
    const fakeClient = {
      applyManifest: vi.fn().mockResolvedValue({
        status: 3, // PARTIAL_SUCCESS
        errorMessage: '',
        results: [doc('forbidden', 'Forbidden'), doc('nostatus', '')],
        total: 2,
        successful: 0,
        failed: 2,
        unchanged: 0,
        conflicts: [],
      }),
    } as unknown as Client<typeof ActionService>

    const res = await applyManifest(fakeClient, { clusterId: 'c', manifest: 'm' })
    expect(res.results?.[0].reason).toBe('Forbidden')
    expect(res.results?.[1].reason).toBeUndefined()
  })

  it('maps field_errors per document; none → undefined, as the Wails path', async () => {
    const cause = { field: 'spec.containers[0].image', message: 'Required value', type: 'FieldValueRequired' }
    const fakeClient = {
      applyManifest: vi.fn().mockResolvedValue({
        status: 1,
        errorMessage: '',
        results: [{ ...doc('invalid', 'Invalid'), fieldErrors: [cause] }, { ...doc('plain', 'Forbidden'), fieldErrors: [] }],
        total: 2,
        successful: 0,
        failed: 2,
        unchanged: 0,
        conflicts: [],
      }),
    } as unknown as Client<typeof ActionService>

    const res = await applyManifest(fakeClient, { clusterId: 'c', manifest: 'm', mode: 'CREATE' })
    expect(res.results?.[0].fieldErrors).toEqual([cause])
    expect(res.results?.[1].fieldErrors).toBeUndefined()
    const sent = (fakeClient.applyManifest as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(sent.mode).toBe(2) // CREATE
  })

  it('maps warnings per document; empty and 0 (or a hub without the fields) → undefined', async () => {
    const fakeClient = {
      applyManifest: vi.fn().mockResolvedValue({
        status: 0,
        errorMessage: '',
        results: [
          { ...doc('warned', ''), status: 0, warnings: ['would violate PodSecurity'], warningsOmitted: 2 },
          { ...doc('quiet', ''), status: 0, warnings: [], warningsOmitted: 0 },
          { ...doc('old-hub', ''), status: 0 },
        ],
        total: 3,
        successful: 3,
        failed: 0,
        unchanged: 0,
        conflicts: [],
      }),
    } as unknown as Client<typeof ActionService>

    const res = await applyManifest(fakeClient, { clusterId: 'c', manifest: 'm' })
    expect(res.results?.[0].warnings).toEqual(['would violate PodSecurity'])
    expect(res.results?.[0].warningsOmitted).toBe(2)
    for (const i of [1, 2]) {
      expect(res.results?.[i].warnings).toBeUndefined()
      expect(res.results?.[i].warningsOmitted).toBeUndefined()
    }
  })
})
