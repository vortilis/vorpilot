/**
 * checkCreateAccess.test.ts — CheckCreateAccess on both transports:
 * the request reaches the binding / AuthService client as is, the answer maps to
 * { allowed, reason }, and an error is thrown to the caller (which treats it as
 * "unknown").
 */
import { describe, it, expect, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import type { AuthService } from '@/gen/scout/v1/auth_pb'

const { CheckCreateAccess } = vi.hoisted(() => ({ CheckCreateAccess: vi.fn() }))
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: vi.fn() }))
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({ CheckCreateAccess }))

import { checkCreateAccess as wailsCheck } from '../wails-sessions'
import { checkCreateAccess as grpcWebCheck } from '../grpcWeb-sessions'

const request = { clusterId: 'prod', group: 'apps', resource: 'deployments', namespace: 'team-a' }

describe('checkCreateAccess', () => {
  it('Wails: passes the four arguments and maps the answer', async () => {
    CheckCreateAccess.mockResolvedValueOnce({ allowed: false, reason: 'no RBAC policy matched' })
    await expect(wailsCheck(request)).resolves.toEqual({ allowed: false, reason: 'no RBAC policy matched' })
    expect(CheckCreateAccess).toHaveBeenCalledWith('prod', 'apps', 'deployments', 'team-a')
    CheckCreateAccess.mockRejectedValueOnce(new Error('Unavailable'))
    await expect(wailsCheck(request)).rejects.toThrow('Unavailable')
  })

  it('gRPC-Web: sends the request and maps the answer', async () => {
    const client = { checkCreateAccess: vi.fn().mockResolvedValue({ allowed: true, reason: '' }) }
    await expect(grpcWebCheck(client as unknown as Client<typeof AuthService>, request))
      .resolves.toEqual({ allowed: true, reason: '' })
    expect(client.checkCreateAccess).toHaveBeenCalledWith(request)
  })
})
