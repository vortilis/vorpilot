/**
 * runtimeConfig.test.ts -- Unit tests for the runtimeConfig singleton service.
 *
 * Tests: init(), get(), getAll(), isInitialized(), idempotency, error handling.
 * Uses _resetForTesting() between tests to reset singleton state.
 */

import { describe, test, expect, vi, beforeEach } from 'vitest'
import { runtimeConfig } from '../runtimeConfig'
import type { ScoutClientAdapter } from '../adapters/types'

/** Create a minimal mock ScoutClientAdapter with only getServerConfig. */
function mockAdapter(
  config?: Record<string, string>,
  shouldReject?: Error
): ScoutClientAdapter {
  return {
    disconnect: vi.fn(),
    getConnectionState: vi.fn().mockReturnValue({ status: 'disconnected' }),
    onConnectionChange: vi.fn().mockReturnValue(() => {}),
    listClusters: vi.fn(),
    watchClusters: vi.fn().mockReturnValue(() => {}),
    probeCluster: vi.fn().mockResolvedValue(undefined),
    watchResources: vi.fn().mockReturnValue(() => {}),
    stopWatchResources: vi.fn(),
    watchKubernetesApiDiscovery: vi.fn().mockReturnValue(() => {}),
    getServerConfig: shouldReject
      ? vi.fn().mockRejectedValue(shouldReject)
      : vi.fn().mockResolvedValue(config ?? {}),
  }
}

describe('runtimeConfig', () => {
  beforeEach(() => {
    runtimeConfig._resetForTesting()
  })

  test('get() returns undefined before init', () => {
    expect(runtimeConfig.get('SCOUT_FIELD_MANAGER')).toBeUndefined()
  })

  test('getAll() returns empty object before init', () => {
    expect(runtimeConfig.getAll()).toEqual({})
  })

  test('isInitialized() returns false before init', () => {
    expect(runtimeConfig.isInitialized()).toBe(false)
  })

  test('init() fetches config and populates store', async () => {
    const adapter = mockAdapter({ SCOUT_FIELD_MANAGER: 'my-manager', OTHER_KEY: 'value' })

    await runtimeConfig.init(adapter)

    expect(adapter.getServerConfig).toHaveBeenCalledOnce()
    expect(runtimeConfig.get('SCOUT_FIELD_MANAGER')).toBe('my-manager')
    expect(runtimeConfig.get('OTHER_KEY')).toBe('value')
    expect(runtimeConfig.isInitialized()).toBe(true)
  })

  test('getAll() returns all config entries after init', async () => {
    const config = { KEY_A: 'a', KEY_B: 'b' }
    const adapter = mockAdapter(config)

    await runtimeConfig.init(adapter)

    expect(runtimeConfig.getAll()).toEqual(config)
  })

  test('get() returns undefined for missing key after init', async () => {
    const adapter = mockAdapter({ SCOUT_FIELD_MANAGER: 'test' })

    await runtimeConfig.init(adapter)

    expect(runtimeConfig.get('NONEXISTENT_KEY')).toBeUndefined()
  })

  test('init() is idempotent -- second call does not fetch again', async () => {
    const adapter = mockAdapter({ SCOUT_FIELD_MANAGER: 'first' })

    await runtimeConfig.init(adapter)
    await runtimeConfig.init(adapter)

    expect(adapter.getServerConfig).toHaveBeenCalledOnce()
  })

  test('init() handles error gracefully -- marks initialized, returns empty config', async () => {
    const adapter = mockAdapter(undefined, new Error('Network error'))
    const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})

    await runtimeConfig.init(adapter)

    expect(runtimeConfig.isInitialized()).toBe(true)
    expect(runtimeConfig.get('SCOUT_FIELD_MANAGER')).toBeUndefined()
    expect(runtimeConfig.getAll()).toEqual({})
    expect(warnSpy).toHaveBeenCalledOnce()

    warnSpy.mockRestore()
  })

  test('init() handles adapter without getServerConfig (optional chaining)', async () => {
    // Adapter without getServerConfig (e.g., WailsAdapter)
    const adapter: ScoutClientAdapter = {
      disconnect: vi.fn(),
      getConnectionState: vi.fn().mockReturnValue({ status: 'disconnected' }),
      onConnectionChange: vi.fn().mockReturnValue(() => {}),
      listClusters: vi.fn(),
      watchClusters: vi.fn().mockReturnValue(() => {}),
      probeCluster: vi.fn().mockResolvedValue(undefined),
      watchResources: vi.fn().mockReturnValue(() => {}),
      stopWatchResources: vi.fn(),
      watchKubernetesApiDiscovery: vi.fn().mockReturnValue(() => {}),
      // No getServerConfig -- simulates WailsAdapter
    }

    await runtimeConfig.init(adapter)

    expect(runtimeConfig.isInitialized()).toBe(true)
    expect(runtimeConfig.getAll()).toEqual({})
  })

  test('_resetForTesting() clears state completely', async () => {
    const adapter = mockAdapter({ KEY: 'value' })
    await runtimeConfig.init(adapter)

    expect(runtimeConfig.get('KEY')).toBe('value')
    expect(runtimeConfig.isInitialized()).toBe(true)

    runtimeConfig._resetForTesting()

    expect(runtimeConfig.get('KEY')).toBeUndefined()
    expect(runtimeConfig.isInitialized()).toBe(false)
  })

  test('init() after reset fetches again', async () => {
    const adapter = mockAdapter({ FIRST: 'a' })
    await runtimeConfig.init(adapter)

    runtimeConfig._resetForTesting()

    const adapter2 = mockAdapter({ SECOND: 'b' })
    await runtimeConfig.init(adapter2)

    expect(runtimeConfig.get('FIRST')).toBeUndefined()
    expect(runtimeConfig.get('SECOND')).toBe('b')
  })
})
