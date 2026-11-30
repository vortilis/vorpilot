/**
 * grpcWeb-interceptors.test.ts -- Unit tests for the core's Connect-ES
 * interceptor: auth failure (an extension's interceptors — its guards and
 * replica routing — belong to it and are tested there).
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { createAuthFailureInterceptor } from '../grpcWeb-interceptors'

// Helper: create a mock "next" function that throws the given error
function mockNextThrows(err: Error) {
  return vi.fn().mockRejectedValue(err)
}

// Helper: create a mock "next" that succeeds
function mockNextSuccess(response: unknown = { stream: false, message: {} }) {
  return vi.fn().mockResolvedValue(response)
}

// Minimal request object for interceptor signature
const fakeReq = { url: '/test', stream: false } as any

describe('createAuthFailureInterceptor', () => {
  let originalLocation: Location

  beforeEach(() => {
    // Save original window.location and replace with a mock
    // to prevent jsdom navigation side effects from window.location.href assignment
    originalLocation = window.location
    Object.defineProperty(window, 'location', {
      writable: true,
      value: { ...originalLocation, href: 'http://localhost/' },
    })
  })

  afterEach(() => {
    Object.defineProperty(window, 'location', {
      writable: true,
      value: originalLocation,
    })
  })

  test('calls disconnect on ConnectError Unauthenticated', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const next = mockNextThrows(new ConnectError('unauthenticated', Code.Unauthenticated))
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow()
    expect(disconnect).toHaveBeenCalledOnce()
  })

  test('calls disconnect on a plain HTTP 401, which Connect-ES maps to Unauthenticated', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const next = mockNextThrows(new ConnectError('HTTP 401', Code.Unauthenticated))
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow()
    expect(disconnect).toHaveBeenCalledOnce()
  })

  test.each([
    'dial tcp 10.0.0.5:4010: connect: connection refused',
    'request took 1.401s: context deadline exceeded',
    'configmaps "app-401" not found',
  ])('does NOT sign out on "401" inside another error: %s', async (message) => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const next = mockNextThrows(new ConnectError(message, Code.Unavailable))

    await expect(interceptor(next)(fakeReq)).rejects.toThrow()
    expect(disconnect).not.toHaveBeenCalled()
    expect(window.location.href).toBe('http://localhost/')
  })

  test('does NOT call disconnect on other errors', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const next = mockNextThrows(new ConnectError('not found', Code.NotFound))
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow()
    expect(disconnect).not.toHaveBeenCalled()
  })

  test('atomic flag prevents second disconnect call', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const err = new ConnectError('unauthenticated', Code.Unauthenticated)
    const next = mockNextThrows(err)
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow()
    await expect(wrapped(fakeReq)).rejects.toThrow()

    expect(disconnect).toHaveBeenCalledOnce()
  })

  test('passes through successful responses', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const response = { stream: false, message: { ok: true } }
    const next = mockNextSuccess(response)
    const wrapped = interceptor(next)

    const result = await wrapped(fakeReq)
    expect(result).toBe(response)
    expect(disconnect).not.toHaveBeenCalled()
  })

  test('re-throws error after disconnect', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const err = new ConnectError('unauthenticated', Code.Unauthenticated)
    const next = mockNextThrows(err)
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow(err)
  })

  test('sets window.location.href to OIDC sign_out on auth failure', async () => {
    const disconnect = vi.fn()
    const interceptor = createAuthFailureInterceptor(disconnect)
    const next = mockNextThrows(new ConnectError('unauthenticated', Code.Unauthenticated))
    const wrapped = interceptor(next)

    await expect(wrapped(fakeReq)).rejects.toThrow()
    expect(window.location.href).toBe('/oauth2/sign_out?rd=/oauth2/start')
  })
})

