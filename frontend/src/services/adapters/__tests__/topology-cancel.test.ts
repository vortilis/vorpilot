/**
 * topology-cancel.test.ts — a topology request that is given up stops in the hub
 * too: gRPC-Web passes the signal on, Wails cancels the request by its ID.
 */
import { beforeEach, describe, expect, test, vi } from 'vitest'

vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: vi.fn(() => () => {}) }))
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({ GetTopology: vi.fn(), CancelTopology: vi.fn() }))

import { CancelTopology, GetTopology } from '../../../../wailsjs/go/backend/ScoutBackend'
import { getTopology as overGrpcWeb } from '../grpcWeb-sessions'
import { getTopology as overWails } from '../wails-sessions'

const request = { clusterId: 'c', namespace: 'ns', resourceType: 'deployments', name: 'web' }

describe('a topology request that is given up', () => {
  beforeEach(() => { vi.clearAllMocks() })

  test('gRPC-Web', async () => {
    const client = { getTopology: vi.fn().mockResolvedValue({ errors: [] }) }
    const { signal } = new AbortController()
    await overGrpcWeb(client as never, request, signal)
    expect(client.getTopology.mock.calls[0][1]).toEqual({ signal })
  })

  test('Wails', async () => {
    let answer!: (response: never) => void
    vi.mocked(GetTopology).mockReturnValue(new Promise((resolve) => { answer = resolve }))
    const given = new AbortController()
    const asked = overWails(request, given.signal)
    given.abort()
    expect(CancelTopology).toHaveBeenCalledExactlyOnceWith(vi.mocked(GetTopology).mock.calls[0][0].requestId)
    answer({ errors: [] } as never)
    await asked
  })

  test('Wails: an answered one is not cancelled', async () => {
    vi.mocked(GetTopology).mockResolvedValue({ errors: [] } as never)
    const given = new AbortController()
    await overWails(request, given.signal)
    given.abort()
    expect(CancelTopology).not.toHaveBeenCalled()
  })
})
