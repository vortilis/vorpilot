/**
 * execSessionStore.wails-errors.test.ts — the Wails half of exec
 * error handling. Desktop routes exec output through the global
 * `scout:exec:output` event instead of a per-session stream callback, so the
 * rules pinned for gRPC-Web in execSessionStore.errors.test.ts are pinned here
 * again: any ErrorEvent ends the session, and a young /bin/bash session whose
 * shell is missing still falls back to /bin/sh instead. The stream end that
 * follows a terminal event must not turn a clean exit into an error.
 */
import { beforeEach, describe, expect, test, vi } from 'vitest'
import { useExecSessionStore } from '../execSessionStore'

const handlers = vi.hoisted(() => ({} as Record<string, (event: unknown) => void>))

const mockClient = vi.hoisted(() => ({
  createExecSession: vi.fn(),
  watchExecOutput: vi.fn(),
  closeExecSession: vi.fn(),
}))

vi.mock('../../../wailsjs/runtime/runtime', () => ({
  EventsOn: vi.fn((name: string, handler: (event: unknown) => void) => {
    handlers[name] = handler
    return () => {}
  }),
  EventsOff: vi.fn(),
}))

vi.mock('../../../wailsjs/go/backend/ScoutBackend', () => ({
  WatchExecOutput: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockClient,
  isWailsMode: true,
}))

const resource = { clusterId: 'orb-spoke', namespace: 'default', name: 'shell', kind: 'Pod' }

async function connectedSession(tabId: string, shell: string, sessionId: string) {
  mockClient.createExecSession.mockResolvedValueOnce({ sessionId, status: 'READY' })
  const store = useExecSessionStore()
  const onError = vi.fn()
  store.attach(tabId, { onData: vi.fn(), onError })
  await store.ensureSession(tabId, resource, shell)
  await vi.waitFor(() => expect(handlers['scout:exec:output']).toBeTypeOf('function'))
  expect(store.getSession(tabId)).toMatchObject({ status: 'connected', sessionId })
  return { store, onError }
}

describe('Wails exec error events', () => {
  beforeEach(() => {
    // Each test gets a fresh store that registers its own global listeners.
    for (const name of Object.keys(handlers)) delete handlers[name]
    mockClient.createExecSession.mockReset()
    mockClient.watchExecOutput.mockReset()
    mockClient.closeExecSession.mockReset().mockResolvedValue({ success: true })
  })

  test.each([true, false])('an error with recoverable=%s ends the session', async (recoverable) => {
    const tabId = `tab-${recoverable}`
    const sessionId = `live-${recoverable}`
    const { store, onError } = await connectedSession(tabId, '/bin/sh', sessionId)

    const error = { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'dial tcp: i/o timeout', recoverable }
    handlers['scout:exec:output']({ sessionId, output: { error } })

    expect(store.getSession(tabId)).toMatchObject({ status: 'error' })
    expect(onError).toHaveBeenCalledWith(error)
    await store.destroySession(tabId)
  })

  test('the stream end after a clean exit does not turn the session into an error', async () => {
    const { store, onError } = await connectedSession('tab-exit', '/bin/sh', 'exit-session')
    handlers['scout:exec:output']({ sessionId: 'exit-session', output: { exit: { exitCode: 0, signal: '', reason: 'COMPLETED', message: '' } } })
    expect(store.getSession('tab-exit')).toMatchObject({ status: 'closed' })

    handlers['scout:exec:error']({ sessionId: 'exit-session', error: 'EOF' })
    expect(store.getSession('tab-exit')).toMatchObject({ status: 'closed' })
    expect(onError).not.toHaveBeenCalled()
    await store.destroySession('tab-exit')
  })

  test('a stream failure of a live session is still an error', async () => {
    const { store, onError } = await connectedSession('tab-cut', '/bin/sh', 'cut-session')
    handlers['scout:exec:error']({ sessionId: 'cut-session', error: 'rpc error: code = Unavailable desc = transport is closing' })
    expect(store.getSession('tab-cut')).toMatchObject({ status: 'error' })
    expect(onError).toHaveBeenCalledWith(expect.objectContaining({ errorCode: 'STREAM_INTERRUPTED' }))
    await store.destroySession('tab-cut')
  })

  test('a detached tab follows its session end and gets a new session when reopened', async () => {
    const { store } = await connectedSession('tab-detached', '/bin/sh', 'old-session')
    store.detach('tab-detached') // collapsed bottom panel: no callbacks
    handlers['scout:exec:output']({ sessionId: 'old-session', output: { exit: { exitCode: 0, signal: '', reason: 'COMPLETED', message: '' } } })
    expect(store.getSession('tab-detached')).toMatchObject({ status: 'closed' })

    mockClient.createExecSession.mockResolvedValueOnce({ sessionId: 'new-session', status: 'READY' })
    store.attach('tab-detached', { onData: vi.fn(), onError: vi.fn() })
    await store.ensureSession('tab-detached', resource, '/bin/sh')
    expect(store.getSession('tab-detached')).toMatchObject({ status: 'connected', sessionId: 'new-session' })
    await store.destroySession('tab-detached')
  })

  test('a late event of a replaced session does not touch the new one', async () => {
    const { store } = await connectedSession('tab-replaced', '/bin/sh', 'first')
    handlers['scout:exec:output']({ sessionId: 'first', output: { exit: { exitCode: 0, signal: '', reason: 'COMPLETED', message: '' } } })
    mockClient.createExecSession.mockResolvedValueOnce({ sessionId: 'second', status: 'READY' })
    await store.ensureSession('tab-replaced', resource, '/bin/sh')
    expect(store.getSession('tab-replaced')).toMatchObject({ status: 'connected', sessionId: 'second' })

    handlers['scout:exec:error']({ sessionId: 'first', error: 'rpc error: code = Unavailable desc = transport is closing' })
    handlers['scout:exec:output']({ sessionId: 'first', output: { error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'late', recoverable: false } } })
    expect(store.getSession('tab-replaced')).toMatchObject({ status: 'connected', sessionId: 'second' })
    await store.destroySession('tab-replaced')
  })

  test('a missing /bin/bash still falls back to /bin/sh instead of ending the session', async () => {
    const { store, onError } = await connectedSession('tab-fallback', '/bin/bash', 'bash-session')
    mockClient.createExecSession.mockResolvedValueOnce({ sessionId: 'sh-session', status: 'READY' })

    handlers['scout:exec:output']({
      sessionId: 'bash-session',
      output: { error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'exec: "/bin/bash": stat /bin/bash: no such file or directory', recoverable: false } },
    })

    await vi.waitFor(() => expect(store.getSession('tab-fallback')).toMatchObject({ status: 'connected', sessionId: 'sh-session', shell: '/bin/sh' }))
    expect(onError).not.toHaveBeenCalled()
    expect(mockClient.closeExecSession).toHaveBeenCalled()
    await store.destroySession('tab-fallback')
  })
})
