/**
 * extension.ts — tests that run with an installed extension.
 *
 * useExtension(ext) installs it before each test of the calling describe
 * block (or file) and resets to the core alone after it — so a component's
 * setup and every store see the same extension, as main.ts arranges in the
 * app. Install before mounting or creating stores.
 */
import { reactive } from 'vue'
import { afterEach, beforeEach, vi } from 'vitest'
import { installExtension, resetExtension } from '@/extensions/registry'
import type { FrontendExtension, IdentityFacts, PortForwardHelper } from '@/extensions/types'

/**
 * A stand-in for an extension's identity: reactive facts the test changes in
 * place; install `source` as the extension's `identity`. Starts as a
 * deployment that tells people apart and has not named the user yet.
 */
export function fakeIdentity(initial: Partial<IdentityFacts> = {}): {
  facts: IdentityFacts
  source: () => IdentityFacts
} {
  const facts = reactive<IdentityFacts>({
    perUser: true, user: '', groups: [], isAdmin: null, known: false, ...initial,
  })
  return { facts, source: () => facts }
}

export function useExtension(extension: FrontendExtension): void {
  beforeEach(() => installExtension(extension))
  afterEach(() => resetExtension())
}

/**
 * A stand-in for an extension's remote port-forward: it records the calls the
 * core makes at its fixed points. The real one comes from an extension.
 */
export function fakePortForwardHelper(overrides: Partial<PortForwardHelper> = {}): PortForwardHelper {
  return {
    remoteCreated: vi.fn(),
    sessionSettled: vi.fn(),
    dispose: vi.fn(),
    ...overrides,
  }
}
