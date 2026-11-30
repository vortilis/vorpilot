/**
 * registry.ts — the one extension of this app instance.
 *
 * main.ts installs it before Pinia exists and before the router is installed
 * into the app, so every store and route sees the same extension from the
 * first read; nothing re-reads a different one later. Without an installed
 * extension the getter returns an empty one: the core alone (Desktop, Server CE).
 *
 * Tests install their own with installExtension() and reset it with
 * resetExtension() (src/test/extension.ts wraps both).
 */
import type { FrontendExtension } from './types'

const NONE: FrontendExtension = Object.freeze({})

let current: FrontendExtension = NONE

/** Install the app's extension. main.ts calls it once, before createPinia(). */
export function installExtension(extension: FrontendExtension): void {
  current = extension
}

/** The installed extension, or an empty one. */
export function extension(): FrontendExtension {
  return current
}

/** Back to the core alone. For tests. */
export function resetExtension(): void {
  current = NONE
}

// Re-evaluating this module would drop the installed extension while main.ts
// does not run again: a change here reloads the page (dev only).
if (import.meta.hot) import.meta.hot.accept(() => window.location.reload())
