/**
 * execSessionStore.shell.test.ts — one exec open is one session.
 *
 * The default (Auto) picks bash or sh inside one session; trying /bin/bash
 * and then /bin/sh used to open, close and reopen a session on every image
 * without bash. A fallback is left only for an image without /bin/sh, and an
 * explicit choice runs as before.
 */
import { beforeEach, describe, expect, test, vi } from 'vitest'
import { AUTO_SHELL, fallbackShell, shellCommand, useExecSessionStore } from '../execSessionStore'

const mockClient = vi.hoisted(() => ({
  createExecSession: vi.fn(),
  watchExecOutput: vi.fn(),
  closeExecSession: vi.fn(),
}))

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockClient,
  isWailsMode: false,
}))

const resource = { clusterId: 'orb-spoke', namespace: 'default', name: 'busybox', kind: 'Pod' }
const commands = () => mockClient.createExecSession.mock.calls.map((call) => call[0].command)

describe('exec shell choice', () => {
  beforeEach(() => {
    mockClient.createExecSession.mockReset().mockResolvedValue({ sessionId: 'live', status: 'READY' })
    mockClient.watchExecOutput.mockReset().mockReturnValue(vi.fn())
    mockClient.closeExecSession.mockReset().mockResolvedValue({ success: true })
  })

  test('Auto runs bash where present, else sh, in one shell process', () => {
    expect(shellCommand(AUTO_SHELL)).toEqual(['/bin/sh', '-c', 'command -v bash >/dev/null 2>&1 && exec bash || exec /bin/sh'])
    expect(shellCommand('/bin/bash')).toEqual(['/bin/bash'])
  })

  test('fallbacks: Auto needs /bin/sh, so bash; bash, sh; nothing else', () => {
    expect(fallbackShell(AUTO_SHELL)).toBe('/bin/bash')
    expect(fallbackShell('/bin/bash')).toBe('/bin/sh')
    expect(fallbackShell('/bin/sh')).toBeNull()
  })

  test('one open with Auto creates one session', async () => {
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })
    await store.ensureSession('tab', resource, AUTO_SHELL)
    expect(commands()).toEqual([shellCommand(AUTO_SHELL)])
    expect(store.getSession('tab')).toMatchObject({ status: 'connected', shell: AUTO_SHELL })
    expect(mockClient.closeExecSession).not.toHaveBeenCalled()
    await store.destroySession('tab')
  })

  test('an image without /bin/sh falls back to bash', async () => {
    mockClient.createExecSession.mockReset()
      .mockResolvedValueOnce({ status: 'ERROR', message: 'exec: "/bin/sh": stat /bin/sh: no such file or directory' })
      .mockResolvedValueOnce({ sessionId: 'bash-session', status: 'READY' })
    const store = useExecSessionStore()
    store.attach('tab-nosh', { onData: vi.fn() })
    await store.ensureSession('tab-nosh', resource, AUTO_SHELL)
    expect(commands()).toEqual([shellCommand(AUTO_SHELL), ['/bin/bash']])
    expect(store.getSession('tab-nosh')).toMatchObject({ status: 'connected', shell: '/bin/bash' })
    await store.destroySession('tab-nosh')
  })

  test('a missing /bin/sh reported on the stream falls back to bash too', async () => {
    mockClient.createExecSession.mockReset()
      .mockResolvedValueOnce({ sessionId: 'auto-session', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'bash-session', status: 'READY' })
    const store = useExecSessionStore()
    store.attach('tab-stream', { onData: vi.fn(), onError: vi.fn() })
    await store.ensureSession('tab-stream', resource, AUTO_SHELL)
    const emit = mockClient.watchExecOutput.mock.calls[0][1]
    emit({ error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'exec: "/bin/sh": stat /bin/sh: no such file or directory', recoverable: false } })
    await vi.waitFor(() => expect(store.getSession('tab-stream')).toMatchObject({ status: 'connected', sessionId: 'bash-session', shell: '/bin/bash' }))
    expect(commands()[1]).toEqual(['/bin/bash'])
    await store.destroySession('tab-stream')
  })

  test('an image with no shell at all ends after two sessions, one fallback', async () => {
    mockClient.createExecSession.mockReset()
      .mockResolvedValueOnce({ sessionId: 'auto-session', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'bash-session', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'sh-session', status: 'READY' })
    const store = useExecSessionStore()
    store.attach('tab-none', { onData: vi.fn(), onError: vi.fn() })
    await store.ensureSession('tab-none', resource, AUTO_SHELL)
    mockClient.watchExecOutput.mock.calls[0][1]({ error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'exec: "/bin/sh": stat /bin/sh: no such file or directory', recoverable: false } })
    await vi.waitFor(() => expect(store.getSession('tab-none')).toMatchObject({ status: 'connected', sessionId: 'bash-session' }))
    mockClient.watchExecOutput.mock.calls[1][1]({ error: { errorCode: 'ERROR_CODE_UNSPECIFIED', message: 'exec: "/bin/bash": stat /bin/bash: no such file or directory', recoverable: false } })
    await vi.waitFor(() => expect(store.getSession('tab-none')).toMatchObject({ status: 'error' }))
    expect(commands()).toEqual([shellCommand(AUTO_SHELL), ['/bin/bash']])
    await store.destroySession('tab-none')
  })

  test('an exit code under Auto comes from inside the shell and does not fall back', async () => {
    const store = useExecSessionStore()
    store.attach('tab-exit', { onData: vi.fn(), onExit: vi.fn() })
    await store.ensureSession('tab-exit', resource, AUTO_SHELL)
    mockClient.watchExecOutput.mock.calls[0][1]({ exit: { exitCode: 127, signal: '', reason: 'COMPLETED', message: '' } })
    expect(store.getSession('tab-exit')).toMatchObject({ status: 'closed', shell: AUTO_SHELL })
    expect(commands()).toEqual([shellCommand(AUTO_SHELL)])
    await store.destroySession('tab-exit')
  })

  test('an explicit /bin/sh runs as is, with no fallback', async () => {
    const store = useExecSessionStore()
    store.attach('tab-sh', { onData: vi.fn() })
    await store.ensureSession('tab-sh', resource, '/bin/sh')
    expect(commands()).toEqual([['/bin/sh']])
    await store.destroySession('tab-sh')
  })
})
