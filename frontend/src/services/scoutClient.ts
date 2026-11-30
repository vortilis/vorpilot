import { inject, type InjectionKey } from 'vue'
import { WailsAdapter } from './adapters/wails'
import { GrpcWebAdapter } from './adapters/grpcWeb'
import type { ScoutClientAdapter } from './adapters/types'
import { extension } from '@/extensions/registry'

// Platform detection: Wails injects window.go
const detectPlatform = (): 'wails' | 'web' => {
  return typeof window !== 'undefined' && 'go' in window ? 'wails' : 'web'
}

/** Check if running in Wails desktop mode (vs gRPC-Web) */
export const isWailsMode = detectPlatform() === 'wails'

// Storage key for settings (must match settingsStore.ts)
const SETTINGS_STORAGE_KEY = 'vorp-settings'
// Default gRPC URL for web mode (Wails uses bufconn, not HTTP).
const DEFAULT_GRPC_URL = window.location.origin

/**
 * Get gRPC URL with fallback:
 * 1. localStorage (user override from Settings)
 * 2. Default (window.location.origin in web, localhost:8080 in Wails)
 */
function getGrpcUrl(): string {
  try {
    const stored = localStorage.getItem(SETTINGS_STORAGE_KEY)
    if (stored) {
      const settings = JSON.parse(stored)
      if (settings.grpcUrl) {
        return settings.grpcUrl
      }
    }
  } catch {
    // Ignore parse errors
  }
  return DEFAULT_GRPC_URL
}

// Module-level singleton to survive HMR
// Without this, HMR creates new adapter instances causing double subscriptions
let singletonClient: ScoutClientAdapter | null = null

// Factory function - returns singleton for same platform
export function createScoutClient(platform?: 'wails' | 'web'): ScoutClientAdapter {
  // Return existing singleton if available
  if (singletonClient) {
    console.log('[ScoutClient] Returning existing singleton')
    return singletonClient
  }

  const p = platform || detectPlatform()
  console.log('[ScoutClient] Creating new client for platform:', p)

  switch (p) {
    case 'wails':
      singletonClient = new WailsAdapter()
      break
    case 'web': {
      const url = getGrpcUrl()
      console.log('[ScoutClient] Using gRPC URL:', url)
      // The installed extension's interceptors and members. Created
      // after Pinia (main.ts), so interceptors may read stores.
      const ext = extension()
      singletonClient = new GrpcWebAdapter(url, {
        interceptors: ext.transportInterceptors?.(),
        parts: ext.adapterParts,
      })
      break
    }
    default:
      throw new Error(`Unknown platform: ${p}`)
  }

  return singletonClient
}

// Vue injection key for type-safe provide/inject
export const ScoutClientKey: InjectionKey<ScoutClientAdapter> = Symbol('ScoutClient')

// Composable for consuming the client
export function useScoutClient(): ScoutClientAdapter {
  const client = inject(ScoutClientKey)
  if (!client) {
    // Fallback to singleton - can happen during component transitions
    if (singletonClient) {
      return singletonClient
    }
    throw new Error('useScoutClient must be used within a component that has ScoutClient provided')
  }
  return client
}

// Export types for convenience
export type { ScoutClientAdapter } from './adapters/types'

// HMR cleanup - disconnect singleton and clear reference
// Prevents handler accumulation across hot reloads
if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    if (singletonClient) {
      console.log('[ScoutClient] HMR dispose - disconnecting')
      singletonClient.disconnect()
      singletonClient = null
    }
  })
}
