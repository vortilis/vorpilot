/**
 * portForwardStore - Manages port-forward session lifecycle
 *
 * Uses embedded Scout sessions on Desktop. Remote sessions (a local helper
 * owns the sockets) exist only with an extension that brings them
 * (extensions/types.ts portForward): the store keeps their states
 * from the open proto and tells the extension when one was created and when
 * it can no longer be handed over. Sessions live in Scout; this store tracks
 * UI state.
 *
 * Key features:
 * - shallowRef for Map: prevents deep reactivity overhead
 * - triggerRef: manual reactivity trigger after Map mutations
 * - Status getters: O(n) lookup for Pod/Service by name
 * - Session getters: for tooltips in tables
 * - Health check interval: 10s background polling
 *
 * Note: Sessions are NOT closed on HMR - they live in Scout backend.
 * Only frontend state (intervals, etc.) is cleaned up.
 */
import { shallowRef, triggerRef, computed } from 'vue'
import { defineStore } from 'pinia'
import { useScoutClient } from '@/services/scoutClient'
import { extension } from '@/extensions/registry'
import type {
  PortForwardCreateResult,
  PortForwardSessionInfo,
  RemotePortForwardState,
} from '@/services/adapters/types'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

// Session status (UI-level, mapped from Scout status)
export type SessionStatus =
  | 'connecting'
  | 'active'
  | 'unhealthy'
  | RemotePortForwardState

/** Parameters for creating a new port-forward session */
export interface CreateSessionParams {
  clusterId: string
  namespace: string
  targetType: 'pod' | 'service'
  targetName: string
  targetPort: number
  localPort: number
  containerName?: string  // Display only
}

export interface PortForwardSession {
  sessionId: string
  clusterId: string
  namespace: string
  targetType: 'pod' | 'service'
  targetName: string
  targetPort: number
  localPort: number
  containerName?: string  // Display only (from ListExposedPorts)
  createdAt: Date
  status: SessionStatus
  mode?: 'embedded' | 'remote'
  closedAt?: Date
  lastHealthCheck?: Date
  healthError?: string
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

// Health check interval (module-level for HMR cleanup)
let healthCheckInterval: ReturnType<typeof setInterval> | null = null

/** Lower is more live; picks the session that describes a Pod/Service row. */
const LIVENESS_RANK: Record<SessionStatus, number> = {
  active: 0,
  attached: 0,
  unhealthy: 1,
  connecting: 2,
  closing: 3,
  'pending-helper': 4,
  closed: 5,
}

export const usePortForwardStore = defineStore('portForward', () => {
  // Get scoutClient for API calls (supports Wails and gRPC-Web)
  const client = useScoutClient()

  // Use shallowRef for Map to avoid deep reactivity overhead (pattern from execSessionStore)
  const sessions = shallowRef<Map<string, PortForwardSession>>(new Map())

  /** The session can no longer be handed over to a helper (extension's business). */
  function settle(sessionId: string): void {
    extension().portForward?.sessionSettled(sessionId)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Getters
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * The most live non-closed session for a Pod/Service, newest on a tie.
   * Several sessions may target one resource; an unattached pending-helper
   * session (e.g. one whose Create response was lost) must not hide an
   * attached one in the row status and tooltip.
   */
  function findLiveSession(
    clusterId: string,
    namespace: string,
    targetType: 'pod' | 'service',
    targetName: string,
  ): PortForwardSession | undefined {
    let best: PortForwardSession | undefined
    for (const session of sessions.value.values()) {
      if (session.status === 'closed' ||
          session.clusterId !== clusterId ||
          session.namespace !== namespace ||
          session.targetType !== targetType ||
          session.targetName !== targetName) {
        continue
      }
      if (!best) {
        best = session
        continue
      }
      const diff = LIVENESS_RANK[session.status] - LIVENESS_RANK[best.status]
      if (diff < 0 || (diff === 0 && session.createdAt.getTime() > best.createdAt.getTime())) {
        best = session
      }
    }
    return best
  }

  /**
   * Get PF status for a Pod by name.
   * Returns null if no active session exists.
   */
  const getPodPfStatus = computed(() =>
    (clusterId: string, namespace: string, podName: string): SessionStatus | null =>
      findLiveSession(clusterId, namespace, 'pod', podName)?.status ?? null
  )

  /**
   * Get PF status for a Service by name.
   * Returns null if no active session exists.
   */
  const getServicePfStatus = computed(() =>
    (clusterId: string, namespace: string, serviceName: string): SessionStatus | null =>
      findLiveSession(clusterId, namespace, 'service', serviceName)?.status ?? null
  )

  /**
   * Count of active sessions (active + unhealthy).
   * Used for sidebar badge.
   */
  const activeSessionCount = computed(() => {
    let count = 0
    for (const session of sessions.value.values()) {
      if (
        session.status === 'active' || session.status === 'unhealthy' ||
        session.status === 'pending-helper' || session.status === 'attached' ||
        session.status === 'closing'
      ) {
        count++
      }
    }
    return count
  })

  /**
   * List of active sessions (not closed).
   * Used for sessions page.
   */
  const activeSessions = computed(() =>
    [...sessions.value.values()].filter(s => s.status !== 'closed')
  )

  /**
   * List of closed sessions.
   * Used for sessions page (gray section).
   */
  const closedSessions = computed(() =>
    [...sessions.value.values()].filter(s => s.status === 'closed')
  )

  // ─────────────────────────────────────────────────────────────────────────
  // Session Lookup (for tooltips)
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Get session for a Pod (for tooltips).
   */
  function getSessionForPod(
    clusterId: string,
    namespace: string,
    podName: string
  ): PortForwardSession | undefined {
    return findLiveSession(clusterId, namespace, 'pod', podName)
  }

  /**
   * Get session for a Service (for tooltips).
   */
  function getSessionForService(
    clusterId: string,
    namespace: string,
    serviceName: string
  ): PortForwardSession | undefined {
    return findLiveSession(clusterId, namespace, 'service', serviceName)
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Actions
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Create a new port-forward session.
   * Calls Scout backend to establish the tunnel.
   */
  async function createSession(params: CreateSessionParams): Promise<PortForwardSession> {
    if (!client.createPortForward && !client.createLocalPortForward) {
      throw new Error('Port forward not supported in this mode')
    }

    const result: PortForwardCreateResult = client.createPortForward
      ? await client.createPortForward(
          params.clusterId, params.namespace, params.targetType, params.targetName,
          params.targetPort, params.localPort,
        )
      : {
          ...(await client.createLocalPortForward!(
            params.clusterId, params.namespace, params.targetType, params.targetName,
            params.targetPort, params.localPort,
          )),
          mode: 'embedded',
        }

    const session: PortForwardSession = {
      sessionId: result.sessionId,
      ...params,
      localPort: result.localPort,
      createdAt: new Date(),
      status: result.mode === 'remote'
        ? 'pending-helper'
        : result.status === 'ACTIVE' ? 'active' : 'connecting',
      mode: result.mode,
    }

    sessions.value.set(result.sessionId, session)
    triggerRef(sessions)  // Manual trigger for UI update

    if (result.mode === 'remote') extension().portForward?.remoteCreated(result, params.targetPort)
    return session
  }

  /**
   * Close a port-forward session.
   * Calls Scout backend to close the tunnel.
   */
  async function closeSession(sessionId: string): Promise<void> {
    if (!client.closePortForwardSession) {
      throw new Error('Port forward not supported in this mode')
    }

    const session = sessions.value.get(sessionId)
    const previousStatus = session?.status
    if (session) {
      session.status = 'closing'
      triggerRef(sessions)
    }
    try {
      const result = await client.closePortForwardSession(sessionId)
      if (!result.success) {
        throw new Error(result.message || 'Scout did not close the port-forward session')
      }
      settle(sessionId)
      if (session) {
        session.status = 'closed'
        session.closedAt = new Date()
        session.healthError = undefined
        triggerRef(sessions)
      }
    } catch (error) {
      if (session && previousStatus) {
        session.status = previousStatus
        session.healthError = error instanceof Error ? error.message : String(error)
        triggerRef(sessions)
      }
      throw error
    }
  }

  /**
   * Remove a session from store (UI cleanup).
   * Session must already be closed in backend.
   */
  function removeSession(sessionId: string): void {
    settle(sessionId)
    sessions.value.delete(sessionId)
    triggerRef(sessions)
  }

  /**
   * Clear all closed sessions from store.
   */
  function clearClosedSessions(): void {
    for (const [id, session] of sessions.value) {
      if (session.status === 'closed') {
        settle(id)
        sessions.value.delete(id)
      }
    }
    triggerRef(sessions)
  }

  /**
   * Update session health status (called by sync).
   */
  function updateSessionHealth(
    sessionId: string,
    healthStatus: string,
    healthError?: string
  ): void {
    const session = sessions.value.get(sessionId)
    if (!session) return

    // Map Scout health status to UI status
    if (healthStatus === 'healthy') {
      session.status = 'active'
      session.healthError = undefined
    } else if (healthStatus === 'unhealthy' || healthStatus === 'degraded') {
      session.status = 'unhealthy'
      session.healthError = healthError
    }
    session.lastHealthCheck = new Date()

    triggerRef(sessions)
  }

  /**
   * Sync sessions with backend for a specific cluster.
   * Used by health check to update sessions of current cluster.
   */
  async function syncWithBackend(clusterId: string): Promise<void> {
    // Desktop retains its local-port reachability probe. The browser has no
    // authority over the helper machine's listener and uses Scout state only.
    if (client.listActiveSessionsWithHealth) {
      const backendSessions = await client.listActiveSessionsWithHealth(clusterId)
      processSyncResults(backendSessions, clusterId)
      return
    }
    if (client.listPortForwardSessions) {
      const backendSessions = await client.listPortForwardSessions(clusterId)
      processSessionInfos(backendSessions, clusterId)
      return
    }
    console.warn('[portForwardStore] port-forward session listing not supported')
  }

  /**
   * Sync ALL sessions from ALL clusters with backend.
   * Used on initialize to discover all existing sessions.
   */
  async function syncAllSessions(): Promise<void> {
    if (client.listAllActiveSessionsWithHealth) {
      const backendSessions = await client.listAllActiveSessionsWithHealth()
      processSyncResults(backendSessions, null) // null = all clusters
      return
    }
    if (client.listPortForwardSessions) {
      const backendSessions = await client.listPortForwardSessions()
      processSessionInfos(backendSessions, null)
      return
    }
    console.warn('[portForwardStore] port-forward session listing not supported')
  }

  /**
   * Process sync results from backend.
   * @param backendSessions - sessions from backend
   * @param clusterId - filter for marking closed (null = all clusters)
   */
  function processSyncResults(
    backendSessions: { sessionInfo: PortForwardSessionInfo; localPortReachable: boolean }[],
    clusterId: string | null
  ): void {
    // Update existing sessions and add new ones
    for (const bh of backendSessions) {
      const bs = bh.sessionInfo
      const existing = sessions.value.get(bs.sessionId)

      if (existing) {
        if (bs.mode === 'remote') {
          existing.status = normalizeRemoteState(bs.remoteState, existing.status)
          if (existing.status !== 'pending-helper') settle(bs.sessionId)
          existing.healthError = bs.healthError
          existing.lastHealthCheck = bs.lastHealthCheck
          triggerRef(sessions)
          continue
        }
        // Resolve effective health: if port unreachable, override to unhealthy
        const effectiveHealth =
          bs.healthStatus === 'healthy' && !bh.localPortReachable
            ? 'unhealthy'
            : bs.healthStatus

        // Provide explicit error message when port is unreachable
        const effectiveError =
          bs.healthStatus === 'healthy' && !bh.localPortReachable
            ? 'Local port unreachable'
            : bs.healthError

        updateSessionHealth(bs.sessionId, effectiveHealth, effectiveError)
      } else {
        // Resolve effective status: if port unreachable, must be unhealthy
        const effectiveStatus: SessionStatus =
          bs.healthStatus === 'healthy' && bh.localPortReachable ? 'active' : 'unhealthy'

        // Provide explicit error when port is unreachable
        const effectiveError =
          bs.healthStatus === 'healthy' && !bh.localPortReachable
            ? 'Local port unreachable'
            : bs.healthError

        // New session discovered (created before UI loaded)
        const newSession: PortForwardSession = {
          sessionId: bs.sessionId,
          clusterId: bs.clusterName,
          namespace: bs.namespace,
          targetType: bs.targetType as 'pod' | 'service',
          targetName: bs.targetName,
          targetPort: bs.podPort,
          localPort: bs.localPort,
          createdAt: bs.createdAt ?? new Date(),
          status: bs.mode === 'remote'
            ? normalizeRemoteState(bs.remoteState)
            : effectiveStatus,
          mode: bs.mode === 'remote' ? 'remote' : 'embedded',
          lastHealthCheck: bs.lastHealthCheck,
          healthError: effectiveError,
        }
        sessions.value.set(bs.sessionId, newSession)
      }
    }

    // Mark sessions as closed if not in backend response
    const backendIds = new Set(backendSessions.map(bh => bh.sessionInfo.sessionId))
    for (const [id, session] of sessions.value) {
      // Filter by cluster if specified, otherwise check all
      const matchesCluster = clusterId === null || session.clusterId === clusterId
      if (matchesCluster && session.status !== 'closed' && !backendIds.has(id)) {
        settle(id)
        session.status = 'closed'
        session.closedAt = new Date()
      }
    }

    triggerRef(sessions)
  }

  function normalizeRemoteState(
    state: PortForwardSessionInfo['remoteState'],
    current?: SessionStatus,
  ): RemotePortForwardState {
    if (state === 'pending-helper' || state === 'attached' || state === 'closing' || state === 'closed') {
      return state
    }
    if (current === 'pending-helper' || current === 'attached' || current === 'closing') {
      return current
    }
    return 'pending-helper'
  }

  function processSessionInfos(
    backendSessions: PortForwardSessionInfo[],
    clusterId: string | null,
  ): void {
    processSyncResults(
      backendSessions.map((sessionInfo) => ({ sessionInfo, localPortReachable: true })),
      clusterId,
    )
  }

  // ─────────────────────────────────────────────────────────────────────────
  // Health Check Lifecycle
  // ─────────────────────────────────────────────────────────────────────────

  /**
   * Start background health check polling.
   * Syncs ALL sessions every 10s (regardless of current cluster).
   */
  function startHealthCheck(): void {
    if (healthCheckInterval) return

    healthCheckInterval = setInterval(() => {
      // Catch errors to prevent unhandled promise rejections
      syncAllSessions().catch((err) => {
        console.warn('[portForwardStore] Health check failed:', err)
      })
    }, 10000) // 10s
  }

  /**
   * Stop background health check polling.
   */
  function stopHealthCheck(): void {
    if (healthCheckInterval) {
      clearInterval(healthCheckInterval)
      healthCheckInterval = null
    }
  }

  /**
   * Initialize store: sync ALL sessions and start health check.
   * Called on app mount for both Wails and gRPC-Web transports.
   */
  async function initialize(): Promise<void> {
    try {
      // Sync all sessions from all clusters (no cluster filter needed).
      await syncAllSessions()
    } catch (error) {
      // Startup must remain usable while Scout or the user's session is still
      // reconnecting. The polling loop will restore sessions on a later tick.
      console.warn('[portForwardStore] Initial session sync failed:', error)
    } finally {
      startHealthCheck()
    }
  }

  /**
   * Cleanup store: stop health check.
   * Called on app unmount.
   */
  function cleanup(): void {
    stopHealthCheck()
    extension().portForward?.dispose()
  }

  return {
    sessions,
    getPodPfStatus,
    getServicePfStatus,
    getSessionForPod,
    getSessionForService,
    activeSessionCount,
    activeSessions,
    closedSessions,
    createSession,
    closeSession,
    removeSession,
    clearClosedSessions,
    updateSessionHealth,
    syncWithBackend,
    processSyncResults,
    processSessionInfos,
    initialize,
    cleanup,
  }
})

// HMR cleanup (pattern from execSessionStore)
// Note: Sessions are NOT closed here - they live in backend (Scout)
// Only cleanup frontend state (intervals, etc.)
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    console.log('[portForwardStore] HMR dispose - stopping health check')
    if (healthCheckInterval) {
      clearInterval(healthCheckInterval)
      healthCheckInterval = null
    }
  })
}
