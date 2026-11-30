/**
 * Tests for portForwardStore
 *
 * Tests port-forward session management:
 * - createSession: creates and adds to map
 * - closeSession: updates status
 * - removeSession: deletes from map
 * - clearClosedSessions: removes all closed
 * - getPodPfStatus: returns correct status
 * - getServicePfStatus: returns correct status
 * - activeSessionCount: counts correctly
 * - syncWithBackend: updates/adds/marks orphans
 *
 * Uses mocked scoutClient and contextStore.
 */
import { describe, test, expect, beforeEach, vi, afterEach } from 'vitest'
import { usePortForwardStore, type PortForwardSession } from '../portForwardStore'
import { fakePortForwardHelper, useExtension } from '@/test/extension'
import { resetExtension } from '@/extensions/registry'
import type {
  LocalPortForwardResult,
  PortForwardCreateResult,
  PortForwardSessionHealth,
  PortForwardSessionInfo,
  CloseSessionResult,
} from '@/services/adapters/types'

// ============================================================
// Mocks
// ============================================================

// Mock scoutClient
const mockScoutClient = {
  createLocalPortForward: vi.fn(),
  createPortForward: undefined as ReturnType<typeof vi.fn> | undefined,
  closePortForwardSession: vi.fn(),
  listActiveSessionsWithHealth: vi.fn(),
  listPortForwardSessions: undefined as ReturnType<typeof vi.fn> | undefined,
}

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockScoutClient,
  isWailsMode: true,
}))

// Mock contextStore
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({
    cluster: 'test-cluster',
  }),
}))

// ============================================================
// Test Helpers
// ============================================================

function createMockSession(overrides: Partial<PortForwardSession> = {}): PortForwardSession {
  return {
    sessionId: 'session-1',
    clusterId: 'test-cluster',
    namespace: 'default',
    targetType: 'pod',
    targetName: 'nginx-pod',
    targetPort: 80,
    localPort: 8080,
    createdAt: new Date('2025-01-01T12:00:00Z'),
    status: 'active',
    ...overrides,
  }
}

// ============================================================
// Tests
// ============================================================

describe('portForwardStore', () => {
  // Remote port-forward is the extension's (extensions/types.ts portForward).
  const helper = fakePortForwardHelper()
  useExtension({ portForward: helper })

  let store: ReturnType<typeof usePortForwardStore>

  beforeEach(() => {
    vi.mocked(helper.remoteCreated).mockClear()
    vi.mocked(helper.sessionSettled).mockClear()
    vi.mocked(helper.dispose).mockClear()
    mockScoutClient.createLocalPortForward = vi.fn()
    mockScoutClient.createPortForward = undefined
    mockScoutClient.closePortForwardSession = vi.fn()
    mockScoutClient.listActiveSessionsWithHealth = vi.fn()
    mockScoutClient.listPortForwardSessions = undefined
    store = usePortForwardStore()
  })

  afterEach(() => {
    // Cleanup health check interval if running
    store.cleanup()
  })

  // ===========================================================================
  // createSession
  // ===========================================================================

  describe('createSession', () => {
    test('creates session and adds to map', async () => {
      const mockResult: LocalPortForwardResult = {
        sessionId: 'new-session-123',
        localPort: 8080,
        status: 'ACTIVE',
      }
      mockScoutClient.createLocalPortForward.mockResolvedValue(mockResult)

      const session = await store.createSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'pod',
        targetName: 'nginx-pod',
        targetPort: 80,
        localPort: 8080,
      })

      expect(session.sessionId).toBe('new-session-123')
      expect(session.localPort).toBe(8080)
      expect(session.status).toBe('active')
      expect(store.sessions.get('new-session-123')).toBeDefined()
    })

    test('sets status to connecting when backend returns non-ACTIVE', async () => {
      const mockResult: LocalPortForwardResult = {
        sessionId: 'connecting-session',
        localPort: 8080,
        status: 'CONNECTING', // Not ACTIVE
      }
      mockScoutClient.createLocalPortForward.mockResolvedValue(mockResult)

      const session = await store.createSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'pod',
        targetName: 'nginx-pod',
        targetPort: 80,
        localPort: 8080,
      })

      expect(session.status).toBe('connecting')
    })

    test('hands a remote result to the extension and keeps no capability itself', async () => {
      const result: PortForwardCreateResult = {
        sessionId: 'remote-session',
        mode: 'remote',
        localPort: 18080,
        token: 'temporary.jwt.token',
        serverAddress: 'grpcs://vorp.example.test:443',
        expiresIn: 300,
      }
      mockScoutClient.createPortForward = vi.fn().mockResolvedValue(result)

      const created = await store.createSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'service',
        targetName: 'web',
        targetPort: 80,
        localPort: 18080,
      })

      expect(created.status).toBe('pending-helper')
      expect(store.sessions.get('remote-session')).toMatchObject({
        mode: 'remote',
        status: 'pending-helper',
      })
      expect(helper.remoteCreated).toHaveBeenCalledExactlyOnceWith(result, 80)
      expect(JSON.stringify(store.sessions.get('remote-session'))).not.toContain('temporary.jwt.token')
      expect(JSON.stringify(created)).not.toContain('temporary.jwt.token')
    })

    test('an embedded result is not the extension’s', async () => {
      mockScoutClient.createLocalPortForward.mockResolvedValue({ sessionId: 'local', localPort: 8080, status: 'ACTIVE' })
      await store.createSession({
        clusterId: 'test-cluster', namespace: 'default', targetType: 'pod',
        targetName: 'nginx-pod', targetPort: 80, localPort: 8080,
      })
      expect(helper.remoteCreated).not.toHaveBeenCalled()
    })

    test('without an extension a remote session is still tracked', async () => {
      resetExtension()
      mockScoutClient.createPortForward = vi.fn().mockResolvedValue({
        sessionId: 'remote-session',
        mode: 'remote',
        localPort: 18080,
        token: 'temporary.jwt.token',
        serverAddress: 'grpcs://vorp.example.test:443',
        expiresIn: 300,
      } satisfies PortForwardCreateResult)

      const created = await store.createSession({
        clusterId: 'test-cluster', namespace: 'default', targetType: 'service',
        targetName: 'web', targetPort: 80, localPort: 18080,
      })

      expect(created.status).toBe('pending-helper')
      expect(helper.remoteCreated).not.toHaveBeenCalled()
    })

    test('settles a remote session once Scout reports attachment', async () => {
      mockScoutClient.createPortForward = vi.fn().mockResolvedValue({
        sessionId: 'remote-session',
        mode: 'remote',
        localPort: 18080,
        token: 'temporary.jwt.token',
        serverAddress: 'grpcs://vorp.example.test:443',
        expiresIn: 300,
      } satisfies PortForwardCreateResult)

      await store.createSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'service',
        targetName: 'web',
        targetPort: 80,
        localPort: 18080,
      })
      store.processSessionInfos([{
        sessionId: 'remote-session', clusterName: 'test-cluster', namespace: 'default',
        targetType: 'service', targetName: 'web', localPort: 18080, podPort: 80,
        mode: 'remote', remoteState: 'pending-helper', healthStatus: 'unknown',
      }], 'test-cluster')
      expect(helper.sessionSettled).not.toHaveBeenCalled()

      store.processSessionInfos([{
        sessionId: 'remote-session',
        clusterName: 'test-cluster',
        namespace: 'default',
        targetType: 'service',
        targetName: 'web',
        localPort: 18080,
        podPort: 80,
        mode: 'remote',
        remoteState: 'attached',
        healthStatus: 'healthy',
      }], 'test-cluster')

      expect(store.sessions.get('remote-session')?.status).toBe('attached')
      expect(helper.sessionSettled).toHaveBeenCalledWith('remote-session')
    })

    test('settles sessions that are closed, removed, cleared or gone, and disposes on cleanup', async () => {
      store.sessions.set('closing', createMockSession({ sessionId: 'closing' }))
      store.sessions.set('removed', createMockSession({ sessionId: 'removed', status: 'closed' }))
      store.sessions.set('cleared', createMockSession({ sessionId: 'cleared', status: 'closed' }))
      store.sessions.set('gone', createMockSession({ sessionId: 'gone', mode: 'remote', status: 'pending-helper' }))
      mockScoutClient.closePortForwardSession.mockResolvedValue({ success: true })

      await store.closeSession('closing')
      store.removeSession('removed')
      store.processSessionInfos([], 'test-cluster')
      store.clearClosedSessions()
      store.cleanup()

      const settled = vi.mocked(helper.sessionSettled).mock.calls.map(([id]) => id)
      for (const id of ['closing', 'removed', 'cleared', 'gone']) expect(settled).toContain(id)
      expect(helper.dispose).toHaveBeenCalledOnce()
    })

    test('throws error when createLocalPortForward not available', async () => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Testing undefined scenario
      mockScoutClient.createLocalPortForward = undefined as any

      await expect(
        store.createSession({
          clusterId: 'test-cluster',
          namespace: 'default',
          targetType: 'pod',
          targetName: 'nginx-pod',
          targetPort: 80,
          localPort: 8080,
        })
      ).rejects.toThrow('Port forward not supported in this mode')
    })
  })

  // ===========================================================================
  // closeSession
  // ===========================================================================

  describe('closeSession', () => {
    test('updates session status to closed', async () => {
      // Setup: add session to store
      store.sessions.set('session-1', createMockSession())

      const mockResult: CloseSessionResult = {
        success: true,
        message: 'Session closed',
      }
      mockScoutClient.closePortForwardSession.mockResolvedValue(mockResult)

      await store.closeSession('session-1')

      const session = store.sessions.get('session-1')
      expect(session?.status).toBe('closed')
      expect(session?.closedAt).toBeDefined()
    })

    test('restores status and exposes the error when Scout rejects close', async () => {
      store.sessions.set('session-1', createMockSession({ status: 'attached', mode: 'remote' }))
      mockScoutClient.closePortForwardSession.mockResolvedValue({
        success: false,
        message: 'helper disconnect timed out',
      })

      await expect(store.closeSession('session-1')).rejects.toThrow('helper disconnect timed out')

      expect(store.sessions.get('session-1')).toMatchObject({
        status: 'attached',
        healthError: 'helper disconnect timed out',
      })
    })

    test('throws error when closePortForwardSession not available', async () => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Testing undefined scenario
      mockScoutClient.closePortForwardSession = undefined as any

      await expect(store.closeSession('session-1')).rejects.toThrow(
        'Port forward not supported in this mode'
      )
    })
  })

  // ===========================================================================
  // removeSession
  // ===========================================================================

  describe('removeSession', () => {
    test('deletes session from map', () => {
      store.sessions.set('session-1', createMockSession())
      expect(store.sessions.has('session-1')).toBe(true)

      store.removeSession('session-1')

      expect(store.sessions.has('session-1')).toBe(false)
    })

    test('handles non-existent session gracefully', () => {
      expect(store.sessions.has('nonexistent')).toBe(false)

      // Should not throw
      store.removeSession('nonexistent')

      expect(store.sessions.size).toBe(0)
    })
  })

  // ===========================================================================
  // clearClosedSessions
  // ===========================================================================

  describe('clearClosedSessions', () => {
    test('removes all closed sessions', () => {
      store.sessions.set('active-1', createMockSession({ sessionId: 'active-1', status: 'active' }))
      store.sessions.set('closed-1', createMockSession({ sessionId: 'closed-1', status: 'closed' }))
      store.sessions.set('closed-2', createMockSession({ sessionId: 'closed-2', status: 'closed' }))
      store.sessions.set('unhealthy-1', createMockSession({ sessionId: 'unhealthy-1', status: 'unhealthy' }))

      expect(store.sessions.size).toBe(4)

      store.clearClosedSessions()

      expect(store.sessions.size).toBe(2)
      expect(store.sessions.has('active-1')).toBe(true)
      expect(store.sessions.has('unhealthy-1')).toBe(true)
      expect(store.sessions.has('closed-1')).toBe(false)
      expect(store.sessions.has('closed-2')).toBe(false)
    })

    test('handles empty map', () => {
      expect(store.sessions.size).toBe(0)

      // Should not throw
      store.clearClosedSessions()

      expect(store.sessions.size).toBe(0)
    })
  })

  // ===========================================================================
  // getPodPfStatus
  // ===========================================================================

  describe('getPodPfStatus', () => {
    test('returns status for matching pod', () => {
      store.sessions.set('session-1', createMockSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'pod',
        targetName: 'nginx-pod',
        status: 'active',
      }))

      const status = store.getPodPfStatus('test-cluster', 'default', 'nginx-pod')

      expect(status).toBe('active')
    })

    test('returns null for non-matching pod', () => {
      store.sessions.set('session-1', createMockSession({
        targetType: 'pod',
        targetName: 'nginx-pod',
      }))

      const status = store.getPodPfStatus('test-cluster', 'default', 'other-pod')

      expect(status).toBeNull()
    })

    test('returns null for closed session', () => {
      store.sessions.set('session-1', createMockSession({
        targetType: 'pod',
        targetName: 'nginx-pod',
        status: 'closed',
      }))

      const status = store.getPodPfStatus('test-cluster', 'default', 'nginx-pod')

      expect(status).toBeNull()
    })

    test('returns null for service target', () => {
      store.sessions.set('session-1', createMockSession({
        targetType: 'service',
        targetName: 'nginx-pod', // Same name but different type
      }))

      const status = store.getPodPfStatus('test-cluster', 'default', 'nginx-pod')

      expect(status).toBeNull()
    })
  })

  // ===========================================================================
  // getServicePfStatus
  // ===========================================================================

  describe('getServicePfStatus', () => {
    test('returns status for matching service', () => {
      store.sessions.set('session-1', createMockSession({
        clusterId: 'test-cluster',
        namespace: 'default',
        targetType: 'service',
        targetName: 'nginx-svc',
        status: 'unhealthy',
      }))

      const status = store.getServicePfStatus('test-cluster', 'default', 'nginx-svc')

      expect(status).toBe('unhealthy')
    })

    test('returns null for non-matching service', () => {
      const status = store.getServicePfStatus('test-cluster', 'default', 'nonexistent-svc')

      expect(status).toBeNull()
    })
  })

  // ===========================================================================
  // activeSessionCount
  // ===========================================================================

  describe('activeSessionCount', () => {
    test('counts active and unhealthy sessions', () => {
      store.sessions.set('active-1', createMockSession({ sessionId: 'active-1', status: 'active' }))
      store.sessions.set('active-2', createMockSession({ sessionId: 'active-2', status: 'active' }))
      store.sessions.set('unhealthy-1', createMockSession({ sessionId: 'unhealthy-1', status: 'unhealthy' }))
      store.sessions.set('closed-1', createMockSession({ sessionId: 'closed-1', status: 'closed' }))
      store.sessions.set('connecting-1', createMockSession({ sessionId: 'connecting-1', status: 'connecting' }))

      expect(store.activeSessionCount).toBe(3) // 2 active + 1 unhealthy
    })

    test('returns 0 for empty map', () => {
      expect(store.activeSessionCount).toBe(0)
    })
  })

  // ===========================================================================
  // activeSessions / closedSessions
  // ===========================================================================

  describe('activeSessions', () => {
    test('returns only non-closed sessions', () => {
      store.sessions.set('active-1', createMockSession({ sessionId: 'active-1', status: 'active' }))
      store.sessions.set('closed-1', createMockSession({ sessionId: 'closed-1', status: 'closed' }))

      const active = store.activeSessions

      expect(active).toHaveLength(1)
      expect(active[0].sessionId).toBe('active-1')
    })
  })

  describe('closedSessions', () => {
    test('returns only closed sessions', () => {
      store.sessions.set('active-1', createMockSession({ sessionId: 'active-1', status: 'active' }))
      store.sessions.set('closed-1', createMockSession({ sessionId: 'closed-1', status: 'closed' }))

      const closed = store.closedSessions

      expect(closed).toHaveLength(1)
      expect(closed[0].sessionId).toBe('closed-1')
    })
  })

  // ===========================================================================
  // syncWithBackend
  // ===========================================================================

  describe('syncWithBackend', () => {
    beforeEach(() => {
      // Restore mock for these tests
      mockScoutClient.listActiveSessionsWithHealth = vi.fn()
    })

    test('adds new sessions from backend', async () => {
      const backendSessions: PortForwardSessionHealth[] = [
        {
          sessionInfo: {
            sessionId: 'backend-session-1',
            clusterName: 'test-cluster',
            namespace: 'default',
            targetType: 'pod',
            targetName: 'nginx-pod',
            localPort: 8080,
            podPort: 80,
            mode: 'embedded',
            healthStatus: 'healthy',
          },
          localPortReachable: true,
        },
      ]
      mockScoutClient.listActiveSessionsWithHealth.mockResolvedValue(backendSessions)

      await store.syncWithBackend('test-cluster')

      expect(store.sessions.has('backend-session-1')).toBe(true)
      const session = store.sessions.get('backend-session-1')
      expect(session?.status).toBe('active')
    })

    test('restores remote lifecycle state without probing the browser local port', async () => {
      const remote: PortForwardSessionInfo = {
        sessionId: 'remote-session',
        clusterName: 'test-cluster',
        namespace: 'default',
        targetType: 'service',
        targetName: 'web',
        localPort: 18080,
        podPort: 80,
        mode: 'remote',
        remoteState: 'attached',
        healthStatus: 'healthy',
      }
      const reachabilityList = mockScoutClient.listActiveSessionsWithHealth
      Object.defineProperty(mockScoutClient, 'listActiveSessionsWithHealth', {
        value: undefined,
        writable: true,
        configurable: true,
      })
      mockScoutClient.listPortForwardSessions = vi.fn().mockResolvedValue([remote])

      await store.syncWithBackend('test-cluster')

      expect(store.sessions.get('remote-session')).toMatchObject({
        mode: 'remote',
        status: 'attached',
      })
      expect(reachabilityList).not.toHaveBeenCalled()
    })

    test('updates existing session health', async () => {
      // Pre-add session to store
      store.sessions.set('session-1', createMockSession({
        sessionId: 'session-1',
        status: 'active',
      }))

      const backendSessions: PortForwardSessionHealth[] = [
        {
          sessionInfo: {
            sessionId: 'session-1',
            clusterName: 'test-cluster',
            namespace: 'default',
            targetType: 'pod',
            targetName: 'nginx-pod',
            localPort: 8080,
            podPort: 80,
            mode: 'embedded',
            healthStatus: 'unhealthy',
            healthError: 'connection refused',
          },
          localPortReachable: false,
        },
      ]
      mockScoutClient.listActiveSessionsWithHealth.mockResolvedValue(backendSessions)

      await store.syncWithBackend('test-cluster')

      const session = store.sessions.get('session-1')
      expect(session?.status).toBe('unhealthy')
      expect(session?.healthError).toBe('connection refused')
    })

    test('marks orphan sessions as closed', async () => {
      // Pre-add session to store (not in backend response)
      store.sessions.set('orphan-session', createMockSession({
        sessionId: 'orphan-session',
        clusterId: 'test-cluster',
        status: 'active',
      }))

      // Backend returns empty list (session was closed externally)
      mockScoutClient.listActiveSessionsWithHealth.mockResolvedValue([])

      await store.syncWithBackend('test-cluster')

      const session = store.sessions.get('orphan-session')
      expect(session?.status).toBe('closed')
      expect(session?.closedAt).toBeDefined()
    })

    test('does not mark sessions from other clusters as orphaned', async () => {
      // Pre-add session from different cluster
      store.sessions.set('other-cluster-session', createMockSession({
        sessionId: 'other-cluster-session',
        clusterId: 'other-cluster', // Different cluster
        status: 'active',
      }))

      mockScoutClient.listActiveSessionsWithHealth.mockResolvedValue([])

      await store.syncWithBackend('test-cluster')

      // Should remain active (different cluster)
      const session = store.sessions.get('other-cluster-session')
      expect(session?.status).toBe('active')
    })

    test('logs warning when listActiveSessionsWithHealth not available', async () => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any -- Testing undefined scenario
      mockScoutClient.listActiveSessionsWithHealth = undefined as any
      const consoleSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

      await store.syncWithBackend('test-cluster')

      expect(consoleSpy).toHaveBeenCalledWith(
        '[portForwardStore] port-forward session listing not supported'
      )
      consoleSpy.mockRestore()
    })
  })

  // ===========================================================================
  // getSessionForPod / getSessionForService
  // ===========================================================================

  describe('getSessionForPod', () => {
    test('returns session for matching pod', () => {
      const session = createMockSession({
        targetType: 'pod',
        targetName: 'nginx-pod',
      })
      store.sessions.set('session-1', session)

      const result = store.getSessionForPod('test-cluster', 'default', 'nginx-pod')

      expect(result).toBeDefined()
      expect(result?.sessionId).toBe('session-1')
    })

    test('returns undefined for no match', () => {
      const result = store.getSessionForPod('test-cluster', 'default', 'nonexistent')

      expect(result).toBeUndefined()
    })

    // An unattached pending-helper session inserted first (e.g.
    // one whose Create response was lost) must not hide the attached one.
    test('prefers an attached session over an earlier pending one', () => {
      store.sessions.set('pending', createMockSession({ sessionId: 'pending', status: 'pending-helper', mode: 'remote' }))
      store.sessions.set('live', createMockSession({ sessionId: 'live', status: 'attached', mode: 'remote' }))

      expect(store.getSessionForPod('test-cluster', 'default', 'nginx-pod')?.sessionId).toBe('live')
      expect(store.getPodPfStatus('test-cluster', 'default', 'nginx-pod')).toBe('attached')
    })

    test('prefers the newest session on equal liveness', () => {
      store.sessions.set('old', createMockSession({ sessionId: 'old', status: 'attached', createdAt: new Date('2025-01-01T12:00:00Z') }))
      store.sessions.set('new', createMockSession({ sessionId: 'new', status: 'attached', createdAt: new Date('2025-01-01T12:05:00Z') }))
      store.sessions.set('closed', createMockSession({ sessionId: 'closed', status: 'closed', createdAt: new Date('2025-01-01T12:10:00Z') }))

      expect(store.getSessionForPod('test-cluster', 'default', 'nginx-pod')?.sessionId).toBe('new')
    })
  })

  describe('getSessionForService', () => {
    test('returns session for matching service', () => {
      const session = createMockSession({
        targetType: 'service',
        targetName: 'nginx-svc',
      })
      store.sessions.set('session-1', session)

      const result = store.getSessionForService('test-cluster', 'default', 'nginx-svc')

      expect(result).toBeDefined()
      expect(result?.sessionId).toBe('session-1')
    })

    test('prefers an active session over a closing one', () => {
      store.sessions.set('closing', createMockSession({ sessionId: 'closing', targetType: 'service', targetName: 'nginx-svc', status: 'closing' }))
      store.sessions.set('active', createMockSession({ sessionId: 'active', targetType: 'service', targetName: 'nginx-svc', status: 'active' }))

      expect(store.getSessionForService('test-cluster', 'default', 'nginx-svc')?.sessionId).toBe('active')
      expect(store.getServicePfStatus('test-cluster', 'default', 'nginx-svc')).toBe('active')
    })
  })

  // ===========================================================================
  // updateSessionHealth
  // ===========================================================================

  describe('updateSessionHealth', () => {
    test('updates status to active for healthy', () => {
      store.sessions.set('session-1', createMockSession({ status: 'connecting' }))

      store.updateSessionHealth('session-1', 'healthy')

      const session = store.sessions.get('session-1')
      expect(session?.status).toBe('active')
      expect(session?.healthError).toBeUndefined()
    })

    test('updates status to unhealthy with error', () => {
      store.sessions.set('session-1', createMockSession({ status: 'active' }))

      store.updateSessionHealth('session-1', 'unhealthy', 'connection timeout')

      const session = store.sessions.get('session-1')
      expect(session?.status).toBe('unhealthy')
      expect(session?.healthError).toBe('connection timeout')
    })

    test('does nothing for non-existent session', () => {
      // Should not throw
      store.updateSessionHealth('nonexistent', 'healthy')

      expect(store.sessions.has('nonexistent')).toBe(false)
    })
  })

  // ===========================================================================
  // processSyncResults - Port Reachability Bug Fixes
  // ===========================================================================

  describe('processSyncResults - port reachability (Bug Fix)', () => {
    beforeEach(() => {
      // Restore mock for these tests
      mockScoutClient.listActiveSessionsWithHealth = vi.fn()
    })

    test('TEST A: should mark existing session as unhealthy when port unreachable', () => {
      // Create existing active session
      const sessionId = 'test-pf-1'
      const session: PortForwardSession = {
        sessionId,
        clusterId: 'cluster-1',
        namespace: 'default',
        targetType: 'pod',
        targetName: 'test-pod',
        targetPort: 5432,
        localPort: 12345,
        createdAt: new Date(),
        status: 'active',
      }
      store.sessions.set(sessionId, session)

      // Sync with backend: healthy but port unreachable
      const backendSessions = [
        {
          sessionInfo: {
            sessionId,
            clusterName: 'cluster-1',
            namespace: 'default',
            targetType: 'pod' as const,
            targetName: 'test-pod',
            podPort: 5432,
            localPort: 12345,
            mode: 'embedded' as const,
            healthStatus: 'healthy',
            createdAt: new Date(),
            lastHealthCheck: new Date(),
          },
          localPortReachable: false, // <- THE BUG: port not reachable
        },
      ]

      store.processSyncResults(backendSessions, 'cluster-1')

      // Assert: status should be unhealthy despite backend saying healthy
      expect(store.sessions.get(sessionId)?.status).toBe('unhealthy')
      expect(store.sessions.get(sessionId)?.healthError).toBe('Local port unreachable')
    })

    test('TEST B: should create new unhealthy session when port unreachable', () => {
      const backendSessions = [
        {
          sessionInfo: {
            sessionId: 'test-pf-new',
            clusterName: 'cluster-1',
            namespace: 'default',
            targetType: 'pod' as const,
            targetName: 'new-pod',
            podPort: 5432,
            localPort: 12346,
            mode: 'embedded' as const,
            healthStatus: 'healthy',
            createdAt: new Date(),
            lastHealthCheck: new Date(),
          },
          localPortReachable: false, // <- port not reachable
        },
      ]

      store.processSyncResults(backendSessions, 'cluster-1')

      // Assert: new session should be unhealthy
      expect(store.sessions.get('test-pf-new')?.status).toBe('unhealthy')
      expect(store.sessions.get('test-pf-new')?.healthError).toBe('Local port unreachable')
    })

    test('TEST C: should keep existing session active when healthy and reachable', () => {
      const sessionId = 'test-pf-2'
      const session: PortForwardSession = {
        sessionId,
        clusterId: 'cluster-1',
        namespace: 'default',
        targetType: 'pod',
        targetName: 'test-pod-2',
        targetPort: 8080,
        localPort: 12347,
        createdAt: new Date(),
        status: 'connecting',
      }
      store.sessions.set(sessionId, session)

      const backendSessions = [
        {
          sessionInfo: {
            sessionId,
            clusterName: 'cluster-1',
            namespace: 'default',
            targetType: 'pod' as const,
            targetName: 'test-pod-2',
            podPort: 8080,
            localPort: 12347,
            mode: 'embedded' as const,
            healthStatus: 'healthy',
            createdAt: new Date(),
            lastHealthCheck: new Date(),
          },
          localPortReachable: true, // <- port IS reachable
        },
      ]

      store.processSyncResults(backendSessions, 'cluster-1')

      // Assert: should transition to active (happy path regression test)
      expect(store.sessions.get(sessionId)?.status).toBe('active')
      expect(store.sessions.get(sessionId)?.healthError).toBeUndefined()
    })

    test('TEST D: should create new active session when healthy and reachable', () => {
      const backendSessions = [
        {
          sessionInfo: {
            sessionId: 'test-pf-active-new',
            clusterName: 'cluster-1',
            namespace: 'default',
            targetType: 'pod' as const,
            targetName: 'active-pod',
            podPort: 3000,
            localPort: 12348,
            mode: 'embedded' as const,
            healthStatus: 'healthy',
            createdAt: new Date(),
            lastHealthCheck: new Date(),
          },
          localPortReachable: true, // <- port IS reachable
        },
      ]

      store.processSyncResults(backendSessions, 'cluster-1')

      // Assert: new session should be active
      expect(store.sessions.get('test-pf-active-new')?.status).toBe('active')
      expect(store.sessions.get('test-pf-active-new')?.healthError).toBeUndefined()
    })
  })
})
