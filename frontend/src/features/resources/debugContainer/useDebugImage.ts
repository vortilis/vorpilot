/**
 * useDebugImage — the image the debug container dialog starts with: the one
 * this person last started a container from, else the administrator's
 * (SCOUT_DEBUG_IMAGE), else the app's own. Only an image that ran is
 * remembered, and only when it is not the default: a default the administrator
 * changes later still reaches everyone who never chose another.
 */
import { runtimeConfig } from '@/services/runtimeConfig'
import { useUserScopedKey } from '@/composables/useUserScopedKey'
import { DEBUG_IMAGE_CONFIG_KEY, DEFAULT_DEBUG_IMAGE } from './debugContainerModel'

const STORAGE_KEY = 'vorp:debug-image'

export function useDebugImage() {
  const storageKey = useUserScopedKey(STORAGE_KEY)

  function defaultImage(): string {
    return runtimeConfig.get(DEBUG_IMAGE_CONFIG_KEY) || DEFAULT_DEBUG_IMAGE
  }

  function initialImage(): string {
    try {
      return (storageKey.value && localStorage.getItem(storageKey.value)) || defaultImage()
    } catch {
      return defaultImage() // storage unavailable
    }
  }

  function remember(image: string): void {
    if (!storageKey.value) return
    try {
      if (image === defaultImage()) localStorage.removeItem(storageKey.value)
      else localStorage.setItem(storageKey.value, image)
    } catch {
      // Storage unavailable or full: the next dialog starts with the default.
    }
  }

  return { initialImage, remember }
}
