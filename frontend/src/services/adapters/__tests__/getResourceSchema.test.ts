/**
 * getResourceSchema.test.ts — GetResourceSchema on both transports: the request reaches the binding / ApiService client as is, the
 * gRPC-Web call carries the caller's AbortSignal, the answer maps to
 * { schemaJson, definitionsJson }, and an error (Unimplemented from an older
 * hub included) is thrown to the caller, which keeps the short form.
 */
import { describe, it, expect, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import { Code, ConnectError } from '@connectrpc/connect'
import type { ApiService } from '@/gen/scout/v1/api_pb'

const { GetResourceSchema } = vi.hoisted(() => ({ GetResourceSchema: vi.fn() }))
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: vi.fn() }))
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({ GetResourceSchema }))

import { getResourceSchema as wailsSchema } from '../wails-actions'
import { getResourceSchema as grpcWebSchema } from '../grpcWeb-actions'

const request = { clusterId: 'prod', group: 'apps', version: 'v1', kind: 'StatefulSet' }
const answer = { schemaJson: '{"type":"object"}', definitionsJson: '{}' }

describe('getResourceSchema', () => {
  it('Wails: passes the four arguments and maps the answer', async () => {
    GetResourceSchema.mockResolvedValueOnce(answer)
    await expect(wailsSchema(request)).resolves.toEqual(answer)
    expect(GetResourceSchema).toHaveBeenCalledWith('prod', 'apps', 'v1', 'StatefulSet')
    GetResourceSchema.mockRejectedValueOnce(new Error('NotFound'))
    await expect(wailsSchema(request)).rejects.toThrow('NotFound')
  })

  it('gRPC-Web: sends the request with the signal and maps the answer', async () => {
    const client = { getResourceSchema: vi.fn().mockResolvedValue(answer) }
    const controller = new AbortController()
    await expect(grpcWebSchema(client as unknown as Client<typeof ApiService>, request, controller.signal))
      .resolves.toEqual(answer)
    expect(client.getResourceSchema).toHaveBeenCalledWith(request, { signal: controller.signal })
  })

  it('gRPC-Web: Unimplemented from an older hub is thrown', async () => {
    const client = { getResourceSchema: vi.fn().mockRejectedValue(new ConnectError('not here', Code.Unimplemented)) }
    await expect(grpcWebSchema(client as unknown as Client<typeof ApiService>, request))
      .rejects.toMatchObject({ code: Code.Unimplemented })
  })
})
