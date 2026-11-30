/**
 * execSessionStore.errors.test.ts — exec error events end the session.
 *
 * Scout closes the exec output stream after any ErrorEvent; `recoverable`
 * only hints that a new session may work. A recoverable error used to leave
 * the tab `connected` over a dead stream with no Reconnect. The /bin/bash →
 * /bin/sh fallback still takes precedence. The Wails path is pinned in
 * execSessionStore.wails-errors.test.ts.
 */
import { beforeEach, describe, expect, test, vi } from 'vitest'
import { useExecSessionStore } from '../execSessionStore'

const mockClient = vi.hoisted(() => ({
  createExecSession: vi.fn(),
  watchExecOutput: vi.fn(),
  closeExecSession: vi.fn(),
}))

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockClient,
  isWailsMode: false,
}))

const resource = { clusterId: 'orb-spoke', namespace: 'default', name: 'shell', kind: 'Pod' }

describe('exec error events', () => {
  beforeEach(() => {
    mockClient.createExecSession.mockReset().mockResolvedValue({ sessionId: 'live', status: 'READY' })
    mockClient.watchExecOutput.mockReset().mockReturnValue(vi.fn())
    mockClient.closeExecSession.mockReset().mockResolvedValue({ success: true })
  })

  test.each([true, false])('an error with recoverable=%s ends the session', async (recoverable) => {
    const store = useExecSessionStore()
    const onError = vi.fn()
    store.attach('tab', { onData: vi.fn(), onError })
    await store.ensureSession('tab', resource, '/bin/sh')
    expect(store.getSession('tab')).toMatchObject({ status: 'connected' })

    const emit = mockClient.watchExecOutput.mock.calls[0][1]
    const error = { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'dial tcp: i/o timeout', recoverable }
    emit({ error })

    expect(store.getSession('tab')).toMatchObject({ status: 'error' })
    expect(onError).toHaveBeenCalledWith(error)
    await store.destroySession('tab')
  })

  test('a detached tab follows its session end and gets a new session when reopened', async () => {
    mockClient.createExecSession.mockReset()
      .mockResolvedValueOnce({ sessionId: 'old-session', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'new-session', status: 'READY' })
    const store = useExecSessionStore()
    store.attach('tab-detached', { onData: vi.fn(), onError: vi.fn() })
    await store.ensureSession('tab-detached', resource, '/bin/sh')
    const emit = mockClient.watchExecOutput.mock.calls[0][1]

    store.detach('tab-detached') // collapsed bottom panel: no callbacks
    emit({ exit: { exitCode: 0, signal: '', reason: 'COMPLETED', message: '' } })
    expect(store.getSession('tab-detached')).toMatchObject({ status: 'closed' })

    store.attach('tab-detached', { onData: vi.fn(), onError: vi.fn() })
    await store.ensureSession('tab-detached', resource, '/bin/sh')
    expect(store.getSession('tab-detached')).toMatchObject({ status: 'connected', sessionId: 'new-session' })
    await store.destroySession('tab-detached')
  })

  test('a missing /bin/bash still falls back to /bin/sh instead of ending the session', async () => {
    mockClient.createExecSession.mockReset()
      .mockResolvedValueOnce({ sessionId: 'bash-session', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'sh-session', status: 'READY' })
    const store = useExecSessionStore()
    const onError = vi.fn()
    store.attach('tab-fallback', { onData: vi.fn(), onError })
    await store.ensureSession('tab-fallback', resource, '/bin/bash')

    const emit = mockClient.watchExecOutput.mock.calls[0][1]
    emit({ error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'exec: "/bin/bash": stat /bin/bash: no such file or directory', recoverable: false } })

    await vi.waitFor(() => expect(store.getSession('tab-fallback')).toMatchObject({ status: 'connected', sessionId: 'sh-session', shell: '/bin/sh' }))
    expect(onError).not.toHaveBeenCalled()
    await store.destroySession('tab-fallback')
  })
})
