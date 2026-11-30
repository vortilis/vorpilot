/**
 * SettingsStore - Application settings persisted to localStorage
 *
 * Currently handles:
 * - gRPC server URL (web mode only)
 * - Hide unavailable clusters in cluster selector
 * - maxDownloadSize: BlobSink size guard in bytes (Safari/fallback only)
 * - defaultShell: preferred local-shell override for the Shell panel (desktop)
 *
 * Settings are loaded from localStorage on init and saved on change.
 * Fallback chain: localStorage -> env variable -> default value
 */
import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

const STORAGE_KEY = 'vorp-settings'
// Default gRPC URL for web mode (Wails uses bufconn, not HTTP).
const DEFAULT_GRPC_URL = window.location.origin
const DEFAULT_MAX_DOWNLOAD_SIZE = 100 * 1024 * 1024 // 100 MB

interface StoredSettings {
  grpcUrl?: string
  hideUnavailableClusters?: boolean
  maxDownloadSize?: number  // bytes; BlobSink limit (Safari/fallback only)
  defaultShell?: string  // shell override value (resolved path or 'auto')
}

export const useSettingsStore = defineStore('settings', () => {
  // Load from localStorage
  let initial: StoredSettings = {}
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored) {
      initial = JSON.parse(stored)
    }
  } catch (e) {
    console.error('[SettingsStore] Failed to parse localStorage:', e)
  }

  // gRPC server URL (only used in web mode)
  const grpcUrl = ref(initial.grpcUrl || '')

  // Hide unavailable clusters in cluster selector (default: false)
  const hideUnavailableClusters = ref(initial.hideUnavailableClusters ?? false)

  // Max download size for BlobSink (Safari/fallback mode) — stored as bytes
  const maxDownloadSize = ref<number>(initial.maxDownloadSize ?? DEFAULT_MAX_DOWNLOAD_SIZE)

  // Preferred local-shell override for the Shell panel (desktop only). Value is a
  // resolved shell path from DetectShells() or 'auto'; written on a successful
  // session start so a broken pick never sticks. Empty = no stored preference.
  const defaultShell = ref<string>(initial.defaultShell ?? '')

  // Persist all settings on change
  function persistSettings(): void {
    try {
      const data: Record<string, unknown> = {
        grpcUrl: grpcUrl.value,
        hideUnavailableClusters: hideUnavailableClusters.value,
        maxDownloadSize: maxDownloadSize.value,
        defaultShell: defaultShell.value,
      }
      localStorage.setItem(STORAGE_KEY, JSON.stringify(data))
    } catch (e) {
      console.error('[SettingsStore] Failed to persist:', e)
    }
  }

  watch(grpcUrl, persistSettings)
  watch(hideUnavailableClusters, persistSettings)
  watch(maxDownloadSize, persistSettings)
  watch(defaultShell, persistSettings)

  /**
   * Set gRPC URL
   */
  function setGrpcUrl(url: string): void {
    grpcUrl.value = url
  }

  /**
   * Get effective gRPC URL with fallback:
   * 1. localStorage value (user override from Settings)
   * 2. Default (window.location.origin in web, localhost:8080 in Wails)
   */
  function getEffectiveGrpcUrl(): string {
    if (grpcUrl.value) {
      return grpcUrl.value
    }
    return DEFAULT_GRPC_URL
  }

  /**
   * Set hide unavailable clusters
   */
  function setHideUnavailableClusters(value: boolean): void {
    hideUnavailableClusters.value = value
  }

  /**
   * Set max download size for BlobSink (in bytes).
   * Only affects Safari and private browsing mode downloads.
   */
  function setMaxDownloadSize(bytes: number): void {
    maxDownloadSize.value = bytes
  }

  /**
   * Set the preferred local-shell override (resolved path or 'auto').
   * Called on a successful shell session start (ShellPanel).
   */
  function setDefaultShell(value: string): void {
    defaultShell.value = value
  }

  return {
    // State
    grpcUrl,
    hideUnavailableClusters,
    maxDownloadSize,
    defaultShell,

    // Actions
    setGrpcUrl,
    getEffectiveGrpcUrl,
    setHideUnavailableClusters,
    setMaxDownloadSize,
    setDefaultShell,
  }
})
