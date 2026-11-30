/**
 * kubeletAccess.test.ts — a refused GetNodeStats in both transports.
 */
import { describe, test, expect } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { isPermissionDenied } from '../kubeletAccess'

describe('isPermissionDenied', () => {
  test('gRPC-Web: the structured code', () => {
    expect(isPermissionDenied(new ConnectError('nodes/proxy forbidden', Code.PermissionDenied))).toBe(true)
    expect(isPermissionDenied(new ConnectError('kubelet down', Code.Unavailable))).toBe(false)
  })

  test("Wails: Go's formatted status in the message", () => {
    expect(isPermissionDenied(new Error('GetNodeStats error: rpc error: code = PermissionDenied desc = forbidden'))).toBe(true)
    expect(isPermissionDenied('rpc error: code = PermissionDenied desc = x')).toBe(true)
    expect(isPermissionDenied(new Error('rpc error: code = Unavailable desc = PermissionDenied in text'))).toBe(false)
    expect(isPermissionDenied(undefined)).toBe(false)
  })
})
