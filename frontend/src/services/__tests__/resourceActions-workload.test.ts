/**
 * resourceActions-workload.test.ts — dual-transport error mapper.
 *
 * Proves classifyGrpcError routes a gRPC `Aborted` (stale resourceVersion /
 * field-ownership conflict) to the conflict path from BOTH transports:
 *  - a structured ConnectError.code (gRPC-Web)
 *  - a stringified Wails error (the Connect-style "[aborted]" bracket form and
 *    the gRPC-Go "code = Aborted" form)
 * and that non-Aborted codes do NOT trigger the conflict path.
 */
import { describe, it, expect } from 'vitest'
import { ConnectError, Code } from '@connectrpc/connect'
import { classifyGrpcError } from '../resourceActions-workload'

describe('classifyGrpcError — dual transport', () => {
  it('routes Aborted→conflict from gRPC-Web ConnectError.code', () => {
    const err = new ConnectError('stale resourceVersion', Code.Aborted)
    expect(classifyGrpcError(err).isConflict).toBe(true)
  })

  it('routes Aborted→conflict from Wails "[aborted] message" string', () => {
    const err = new Error(
      '[aborted] the object has been modified; please apply your changes to the latest version'
    )
    expect(classifyGrpcError(err).isConflict).toBe(true)
  })

  it('routes Aborted→conflict from gRPC-Go "code = Aborted" string', () => {
    const err = new Error('rpc error: code = Aborted desc = the object has been modified')
    expect(classifyGrpcError(err).isConflict).toBe(true)
  })

  it('NotFound / PermissionDenied / InvalidArgument route to error toast (not conflict)', () => {
    expect(classifyGrpcError(new Error('[not_found] x')).isConflict).toBe(false)
    expect(classifyGrpcError(new Error('[permission_denied] x')).isConflict).toBe(false)
    expect(classifyGrpcError(new Error('[invalid_argument] x')).isConflict).toBe(false)
    expect(classifyGrpcError(new ConnectError('x', Code.NotFound)).isConflict).toBe(false)
  })

  it('words a gRPC-Go error as the other transport\'s, brackets in its message left alone', () => {
    expect(classifyGrpcError(new Error('rpc error: code = Unavailable desc = connection refused')))
      .toEqual({ code: 'unavailable', friendlyMessage: 'Service unavailable: connection refused', isConflict: false })
    expect(classifyGrpcError(new Error('rpc error: code = InvalidArgument desc = containers[name] is bad')))
      .toEqual({ code: 'invalid_argument', friendlyMessage: 'Invalid request: containers[name] is bad', isConflict: false })
  })
})
