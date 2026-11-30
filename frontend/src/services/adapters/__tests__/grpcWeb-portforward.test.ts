// grpcWeb-portforward.test.ts — the open proto's port-forward calls on the
// browser transport: the session list keeps the remote state, Close keeps a
// refusal. Remote Create is an extension's (adapterParts).
import { describe, expect, it, vi } from 'vitest'
import type { Client } from '@connectrpc/connect'
import { SessionService } from '@/gen/scout/v1/session_pb.js'
import { closePortForwardSession, listPortForwardSessions } from '../grpcWeb-portforward'

describe('gRPC-Web port-forward adapter', () => {
  it('maps lifecycle state and preserves close failures', async () => {
    const fakeClient = {
      listPortForwardSessions: vi.fn().mockResolvedValue({
        sessions: [{
          sessionId: 'remote-1',
          clusterName: 'cluster-1',
          namespace: 'default',
          targetType: 'service',
          targetName: 'web',
          localPort: 18080,
          podPort: 80,
          mode: 'remote',
          remoteState: 'attached',
          healthStatus: 'healthy',
        }],
      }),
      closeSession: vi.fn().mockResolvedValue({ success: false, message: 'still attached' }),
    } as unknown as Client<typeof SessionService>

    const sessions = await listPortForwardSessions(fakeClient, 'cluster-1')
    expect(sessions[0]).toMatchObject({ mode: 'remote', remoteState: 'attached' })
    expect(await closePortForwardSession(fakeClient, 'remote-1')).toEqual({
      success: false,
      message: 'still attached',
    })
  })
})
