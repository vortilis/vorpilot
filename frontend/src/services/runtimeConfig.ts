/**
 * runtimeConfig.ts -- Singleton service for server-side runtime configuration.
 *
 * Fetches exposed config from Scout's GetConfig RPC once at startup.
 * Provides reactive get(key) accessor for reading config values.
 *
 * Usage:
 *   import { runtimeConfig } from '@/services/runtimeConfig'
 *   // In App.vue onMounted:
 *   await runtimeConfig.init(scoutClient)
 *   // In any component:
 *   const value = runtimeConfig.get('SCOUT_FIELD_MANAGER')
 */

import { shallowRef } from 'vue'
import type { ScoutClientAdapter } from './adapters/types'

/** Internal reactive store -- shallowRef because we replace the whole object, never mutate */
const configMap = shallowRef<Record<string, string>>({})

/**
 * Whether init() has finished (prevents double-fetch). Reactive, so a view can
 * tell "still loading" from "loaded without this key" even when the fetch
 * failed and configMap never changed.
 */
const initialized = shallowRef(false)

/**
 * Fetch server config from Scout. Called once at startup.
 * Silently logs and returns on error (non-critical -- app works without config).
 */
async function init(client: ScoutClientAdapter): Promise<void> {
  if (initialized.value) return

  try {
    const config = await client.getServerConfig?.()
    if (config) {
      configMap.value = config
      console.info('[RuntimeConfig] Loaded', Object.keys(config).length, 'config keys')
    }
  } catch (err) {
    console.warn('[RuntimeConfig] Failed to fetch server config:', err)
  } finally {
    initialized.value = true
  }
}

/**
 * Get a config value by key. Returns undefined if key not present or init not called.
 * Reactive: components using this in computed/template will re-render if config changes.
 */
function get(key: string): string | undefined {
  return configMap.value[key]
}

/**
 * Get all config entries. Returns empty object if init not called.
 */
function getAll(): Record<string, string> {
  return configMap.value
}

/**
 * Check if init() has been called (regardless of success/failure).
 */
function isInitialized(): boolean {
  return initialized.value
}

/**
 * Reset state -- for testing only. Clears config and resets the initialized flag.
 */
function _resetForTesting(): void {
  configMap.value = {}
  initialized.value = false
}

export const runtimeConfig = {
  init,
  get,
  getAll,
  isInitialized,
  _resetForTesting,
}
