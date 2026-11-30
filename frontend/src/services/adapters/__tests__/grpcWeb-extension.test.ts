/**
 * grpcWeb-extension.test.ts — what an extension adds to the gRPC-Web adapter:
 * its members are built over the adapter's own transport and
 * origin and assigned onto the adapter (never over a core member; remote
 * port-forward's Create is an extension's), and its interceptors
 * run after the core's auth-failure interceptor, in their order.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import type { Interceptor, Transport } from '@connectrpc/connect'
import type { ScoutClientAdapter } from '../types'

const captured = vi.hoisted(() => ({ interceptors: [] as unknown[] }))
const AUTH = vi.hoisted(() => Symbol('auth'))

vi.mock('@connectrpc/connect-web', () => ({
  createGrpcWebTransport: (options: { interceptors: unknown[] }) => {
    captured.interceptors = options.interceptors
    return { kind: 'transport' }
  },
}))
vi.mock('../grpcWeb-interceptors', () => ({
  createAuthFailureInterceptor: () => AUTH,
}))

import { GrpcWebAdapter } from '../grpcWeb'

beforeEach(() => {
  captured.interceptors = []
})

describe('GrpcWebAdapter with an extension', () => {
  test('without one: only auth', () => {
    new GrpcWebAdapter('http://hub')
    expect(captured.interceptors).toEqual([AUTH])
  })

  test("the extension's interceptors follow auth, in order", () => {
    const first = (() => {}) as unknown as Interceptor
    const second = (() => {}) as unknown as Interceptor
    new GrpcWebAdapter('http://hub', { interceptors: [first, second] })
    expect(captured.interceptors).toEqual([AUTH, first, second])
  })

  test('its parts are built over the adapter transport and origin, and land on the adapter', () => {
    let seen: Transport | null = null
    let seenUrl = ''
    // Any member works; an optional one the gRPC-Web adapter lacks stands in
    // for an extension's own (declared by module augmentation).
    const forceRevalidateClusters = vi.fn()
    const adapter: ScoutClientAdapter = new GrpcWebAdapter('https://hub.example.test:8443/grpc', {
      parts: (transport, baseUrl) => {
        seen = transport
        seenUrl = baseUrl
        return { forceRevalidateClusters }
      },
    })
    expect(seen).toEqual({ kind: 'transport' })
    // The origin the adapter was built with (a Settings override included), not the page's.
    expect(seenUrl).toBe('https://hub.example.test:8443/grpc')
    expect(adapter.forceRevalidateClusters).toBe(forceRevalidateClusters)
  })

  test('creating a port-forward is not a core member: an extension may add it', () => {
    const createPortForward = vi.fn()
    const adapter: ScoutClientAdapter = new GrpcWebAdapter('http://hub', { parts: () => ({ createPortForward }) })
    expect(adapter.createPortForward).toBe(createPortForward)
    const core: ScoutClientAdapter = new GrpcWebAdapter('http://hub')
    expect(core.createPortForward).toBeUndefined()
  })

  test('a part may not replace a core member', () => {
    expect(() => new GrpcWebAdapter('http://hub', { parts: () => ({ getNodeStats: vi.fn() }) }))
      .toThrow('adapter part "getNodeStats" would replace a member of the core adapter')
  })
})
