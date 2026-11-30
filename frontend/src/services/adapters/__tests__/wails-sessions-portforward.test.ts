/**
 * wails-sessions-portforward.test.ts — the Desktop port-forward list over the
 * Wails bindings. Desktop's Scout runs embedded sessions only and the binding
 * carries no mode: every list function marks its sessions 'embedded' and turns
 * the Go time strings into Dates.
 */
import { describe, test, expect, vi } from 'vitest'

vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: vi.fn(() => () => {}) }))

const session = {
  sessionId: 's-1', clusterName: 'c', namespace: 'default', targetType: 'pod', targetName: 'web',
  localPort: 8080, podPort: 80, healthStatus: 'healthy',
  createdAt: '2026-11-16T10:00:00Z', lastHealthCheck: '2026-11-16T10:01:00Z', lastHealthy: '',
}

vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  ListActiveSessions: vi.fn(async () => [session]),
  ListAllActiveSessions: vi.fn(async () => [session]),
  ListActiveSessionsWithHealth: vi.fn(async () => [{ sessionInfo: session, localPortReachable: true }]),
  ListAllActiveSessionsWithHealth: vi.fn(async () => [{ sessionInfo: session, localPortReachable: true }]),
}))

import {
  listActiveSessions, listAllActiveSessions, listActiveSessionsWithHealth, listAllActiveSessionsWithHealth,
} from '../wails-sessions'

describe('Desktop port-forward list', () => {
  test.each([
    ['listActiveSessions', () => listActiveSessions('c')],
    ['listAllActiveSessions', () => listAllActiveSessions()],
  ])('%s marks sessions embedded', async (_name, list) => {
    const [info] = await list()
    expect(info.mode).toBe('embedded')
    expect(info.createdAt).toEqual(new Date('2026-11-16T10:00:00Z'))
    expect(info.lastHealthy).toBeUndefined()
    expect('remoteState' in info).toBe(false)
  })

  test.each([
    ['listActiveSessionsWithHealth', () => listActiveSessionsWithHealth('c')],
    ['listAllActiveSessionsWithHealth', () => listAllActiveSessionsWithHealth()],
  ])('%s marks sessions embedded', async (_name, list) => {
    const [health] = await list()
    expect(health.sessionInfo.mode).toBe('embedded')
    expect(health.sessionInfo.lastHealthCheck).toEqual(new Date('2026-11-16T10:01:00Z'))
    expect(health.localPortReachable).toBe(true)
  })
})
