/**
 * logStreamErrors.test.ts — a log stream's startup failure as the gRPC-Web
 * adapter reads it: a FailedPrecondition that names a rejected cluster
 * credential stops the panel (AUTHENTICATION_FAILED) with what to do; the same
 * code from a cluster not ready yet stays unclassified, so the panel retries.
 * The Wails half is in wails-sessions.test.ts.
 *
 * @see services/adapters/logStreamErrors.ts
 */
import { describe, test, expect } from 'vitest'
import { Code, ConnectError } from '@connectrpc/connect'
import { logTransportErrorCode, logTransportErrorMessage } from '../grpcWeb-sessions'
import {
  CLUSTER_CREDENTIALS_REJECTED,
  SERVER_CREDENTIALS_REJECTED_MESSAGE,
  rejectsClusterCredentials,
} from '../logStreamErrors'

const rejected = new ConnectError(
  `failed to start pod log stream: ${CLUSTER_CREDENTIALS_REJECTED}: Unauthorized`, Code.FailedPrecondition)
const notReady = new ConnectError('cluster "prod" is not ready for resource access', Code.FailedPrecondition)

describe('a rejected cluster credential over gRPC-Web', () => {
  test('stops the panel with what to do', () => {
    expect(logTransportErrorCode(rejected)).toBe('AUTHENTICATION_FAILED')
    expect(logTransportErrorMessage(rejected)).toBe(SERVER_CREDENTIALS_REJECTED_MESSAGE)
  })

  test('a cluster not ready yet stays unclassified', () => {
    expect(logTransportErrorCode(notReady)).toBeUndefined()
    expect(logTransportErrorMessage(notReady)).toBe(notReady.message)
  })

  test('the phrase under another code is not a rejected credential', () => {
    const unavailable = new ConnectError(CLUSTER_CREDENTIALS_REJECTED, Code.Unavailable)
    expect(logTransportErrorCode(unavailable)).toBeUndefined()
  })

  test('rejectsClusterCredentials matches Scout\'s phrase only', () => {
    expect(rejectsClusterCredentials(rejected.rawMessage)).toBe(true)
    expect(rejectsClusterCredentials('Unauthorized')).toBe(false)
  })
})
