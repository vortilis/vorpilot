/**
 * grpcWeb-auth-401.test.ts — a plain HTTP 401 still signs the user out through
 * the real Connect-ES gRPC-Web transport.
 *
 * The auth-failure interceptor checks only Code.Unauthenticated: the former
 * "401" substring heuristic signed users out on ports, durations and names.
 * That relies on Connect-ES mapping an HTTP 401 (oauth2-proxy / ext_authz,
 * HTML body, no grpc-status) to Code.Unauthenticated before it reads the body,
 * for unary calls and for opening a server stream. This test pins that
 * mapping, so a Connect-ES upgrade that changes it fails here.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import { Code, ConnectError, createClient } from '@connectrpc/connect'
import { createGrpcWebTransport } from '@connectrpc/connect-web'
import { SystemService } from '@/gen/scout/v1/system_pb'
import { ObservabilityService } from '@/gen/scout/v1/observability_pb'
import { createAuthFailureInterceptor } from '../grpcWeb-interceptors'

const unauthorizedHtml = async () =>
  new Response('<html><body>Sign in</body></html>', { status: 401, headers: { 'content-type': 'text/html' } })

function clientsWith(disconnect: () => void) {
  const transport = createGrpcWebTransport({
    baseUrl: 'https://vorp.example.test',
    fetch: vi.fn(unauthorizedHtml) as unknown as typeof fetch,
    interceptors: [createAuthFailureInterceptor(disconnect)],
  })
  return { system: createClient(SystemService, transport), observability: createClient(ObservabilityService, transport) }
}

describe('HTTP 401 through the gRPC-Web transport', () => {
  let originalLocation: Location

  beforeEach(() => {
    originalLocation = window.location
    Object.defineProperty(window, 'location', { writable: true, value: { ...originalLocation, href: 'http://localhost/' } })
  })

  afterEach(() => {
    Object.defineProperty(window, 'location', { writable: true, value: originalLocation })
  })

  test('a unary call becomes Unauthenticated and signs out', async () => {
    const disconnect = vi.fn()
    const { system } = clientsWith(disconnect)

    const error = await system.getVersion({}).catch((e: unknown) => e)
    expect(error).toBeInstanceOf(ConnectError)
    expect((error as ConnectError).code).toBe(Code.Unauthenticated)
    expect(disconnect).toHaveBeenCalledOnce()
    expect(window.location.href).toBe('/oauth2/sign_out?rd=/oauth2/start')
  })

  test('opening a server stream becomes Unauthenticated and signs out', async () => {
    const disconnect = vi.fn()
    const { observability } = clientsWith(disconnect)

    let caught: unknown
    try {
      for await (const _ of observability.watchPodLogs({ clusterId: 'c1', namespace: 'ns', podName: 'p' })) {
        // no message is expected before the failure
      }
    } catch (e) {
      caught = e
    }
    expect(caught).toBeInstanceOf(ConnectError)
    expect((caught as ConnectError).code).toBe(Code.Unauthenticated)
    expect(disconnect).toHaveBeenCalledOnce()
  })
})
