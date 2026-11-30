/**
 * useResourceTableDecorators.connectionTooltip.test.ts — needs-auth augmentation.
 *
 * Locks the connectionTooltip precedence for the typed needs-auth signal: the
 * 'needs-auth' branch returns the fixed copy ("Cluster needs
 * sign-in — data is frozen") and must not be shadowed by the streaming/cached
 * default. The sibling health states (reconnecting/error/stale) are exercised
 * alongside so the whole switch is covered, not just the new arm.
 *
 * The portForward store is stubbed to a no-op since connectionTooltip does not
 * touch it — only refs drive this computed.
 */
import { describe, it, expect, vi } from 'vitest'
import { ref } from 'vue'
import type { UseResourceTableDecoratorsOptions } from '../useResourceTableDecorators'

vi.mock('@/stores/portForwardStore', () => ({
  usePortForwardStore: () => ({
    getPodPfStatus: vi.fn(() => null),
    getServicePfStatus: vi.fn(() => null),
    getSessionForPod: vi.fn(() => undefined),
    getSessionForService: vi.fn(() => undefined),
  }),
}))

import { useResourceTableDecorators } from '../useResourceTableDecorators'

type Health = UseResourceTableDecoratorsOptions['connectionHealth']['value']

function makeDecorators(opts: { health: Health; streaming?: boolean }) {
  const options: UseResourceTableDecoratorsOptions = {
    resourceType: ref('pods'),
    clusterId: ref('c1'),
    status: ref(opts.streaming ? 'streaming' : 'cached'),
    connectionHealth: ref(opts.health),
    connectionError: ref({ code: 'X', message: 'boom', isRetryable: true }),
    lastUpdate: ref(null),
    sortedFilteredItems: ref([]),
    totalItemCount: ref(0),
    columns: ref([]),
  }
  return useResourceTableDecorators(options)
}

describe('useResourceTableDecorators — connectionTooltip needs-auth', () => {
  it("returns the fixed sign-in copy on 'needs-auth'", () => {
    const { connectionTooltip } = makeDecorators({ health: 'needs-auth' })
    expect(connectionTooltip.value).toBe('Cluster needs sign-in — data is frozen')
  })

  it("needs-auth copy wins over the streaming default", () => {
    // Even with status === 'streaming', the health switch takes priority.
    const { connectionTooltip } = makeDecorators({ health: 'needs-auth', streaming: true })
    expect(connectionTooltip.value).toBe('Cluster needs sign-in — data is frozen')
  })

  it("falls back to Streaming/Cached when health is 'live'", () => {
    expect(makeDecorators({ health: 'live', streaming: true }).connectionTooltip.value).toBe('Streaming')
    expect(makeDecorators({ health: 'live' }).connectionTooltip.value).toBe('Cached')
  })

  it('covers the sibling health arms (reconnecting / error / stale)', () => {
    expect(makeDecorators({ health: 'reconnecting' }).connectionTooltip.value).toContain('Reconnecting')
    expect(makeDecorators({ health: 'error' }).connectionTooltip.value).toContain('Error')
    expect(makeDecorators({ health: 'stale' }).connectionTooltip.value).toBe('No heartbeat — connection may be lost')
  })
})

describe('useResourceTableDecorators — connectionTooltip degraded', () => {
  it('names the reason and says nothing was closed, even while streaming', () => {
    const options: UseResourceTableDecoratorsOptions = {
      resourceType: ref('pods'),
      clusterId: ref('remote-a'),
      status: ref('streaming'),
      connectionHealth: ref('degraded'),
      degradedSummary: ref('Degraded · tunnel unavailable'),
      connectionError: ref(null),
      lastUpdate: ref(null),
      sortedFilteredItems: ref([]),
      totalItemCount: ref(0),
      columns: ref([]),
    }
    expect(useResourceTableDecorators(options).connectionTooltip.value)
      .toBe('Degraded · tunnel unavailable — data may lag; open sessions stay open')
  })

  it('falls back to plain "Degraded" without a summary', () => {
    expect(makeDecorators({ health: 'degraded' }).connectionTooltip.value)
      .toBe('Degraded — data may lag; open sessions stay open')
  })
})
