/**
 * execSessionStore.close.test.ts — how the exec store opens and closes backend
 * sessions: a session whose watch cannot start is closed and never shown, a
 * session is closed before its watch is cancelled (disconnect, fatal input,
 * tab removal, shell fallback), a stalled Close times out, a Create that
 * returns after the tab moved on is closed without reviving the tab.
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

const resource = {
  clusterId: 'spoke',
  namespace: 'default',
  name: 'shell',
  kind: 'Pod',
}

describe('exec session open and close', () => {
  beforeEach(() => {
    mockClient.createExecSession.mockReset()
    mockClient.watchExecOutput.mockReset()
    mockClient.closeExecSession.mockReset().mockResolvedValue({ success: true })
  })

  test('a watch that cannot start during the Create-to-Watch handoff closes the session and leaves no stale session ID', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'orphan', status: 'READY' })
    mockClient.watchExecOutput.mockImplementation(() => {
      throw new Error('watch could not start')
    })
    const store = useExecSessionStore()

    expect(await store.ensureSession('tab', resource, '/bin/sh')).toBeNull()
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('orphan', expect.any(AbortSignal))
    expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'error' })

    await store.destroySession('tab')
    expect(store.getSession('tab')).toBeUndefined()
    expect(mockClient.closeExecSession).toHaveBeenCalledTimes(1)
  })

  test('the watch starts before the session becomes connected', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    const store = useExecSessionStore()
    mockClient.watchExecOutput.mockImplementation(() => {
      expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'connecting' })
      return unsubscribe
    })

    expect(await store.ensureSession('tab', resource, '/bin/sh')).toMatchObject({
      sessionId: 'ready', status: 'connected',
    })
    await store.destroySession('tab')
    expect(unsubscribe).toHaveBeenCalledOnce()
  })

  test('tab removal forgets local session even when backend Close fails', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    mockClient.closeExecSession.mockRejectedValue(new Error('transport unavailable'))
    const store = useExecSessionStore()
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})

    try {
      await store.ensureSession('tab', resource, '/bin/sh')
      await store.destroySession('tab')
      expect(mockClient.closeExecSession).toHaveBeenCalledWith('ready', expect.any(AbortSignal))
      expect(unsubscribe).toHaveBeenCalledOnce()
      expect(store.getSession('tab')).toBeUndefined()
    } finally {
      warn.mockRestore()
    }
  })

  test('Disconnect closes the backend session before cancelling its watch', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    let finishClose!: (value: { success: boolean }) => void
    mockClient.closeExecSession.mockReturnValue(new Promise(resolve => { finishClose = resolve }))
    const store = useExecSessionStore()
    const write = vi.fn()

    await store.ensureSession('tab', resource, '/bin/sh')
    const pending = store.disconnectSession('tab', write)
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('ready', expect.any(AbortSignal))
    expect(unsubscribe).not.toHaveBeenCalled()
    expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'idle' })

    finishClose({ success: true })
    await pending
    expect(unsubscribe).toHaveBeenCalledOnce()
    expect(write).toHaveBeenCalledWith('\r\n[Disconnected]\r\n')
  })

  test('Disconnect times out a stalled Close and releases its watch', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    mockClient.closeExecSession.mockReturnValue(new Promise(() => {}))
    const store = useExecSessionStore()
    const write = vi.fn()
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})

    try {
      await store.ensureSession('tab', resource, '/bin/sh')
      vi.useFakeTimers()
      const pending = store.disconnectSession('tab', write)
      const signal = mockClient.closeExecSession.mock.calls[0][1] as AbortSignal
      expect(unsubscribe).not.toHaveBeenCalled()

      await vi.advanceTimersByTimeAsync(7000)
      await pending
      expect(signal.aborted).toBe(true)
      expect(unsubscribe).toHaveBeenCalledOnce()
      expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'error' })
      expect(write).toHaveBeenCalledWith('\r\n[Disconnect failed: Exec session close timed out]\r\n')
    } finally {
      vi.useRealTimers()
      error.mockRestore()
    }
  })

  test('fatal input closes the backend session before cancelling its watch', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    let finishClose!: (value: { success: boolean }) => void
    mockClient.closeExecSession.mockReturnValue(new Promise(resolve => { finishClose = resolve }))
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn(), onError: vi.fn() })

    await store.ensureSession('tab', resource, '/bin/sh')
    store.sendData('tab', Uint8Array.of(65))
    await vi.waitFor(() => expect(mockClient.closeExecSession).toHaveBeenCalledWith('ready', expect.any(AbortSignal)))
    expect(unsubscribe).not.toHaveBeenCalled()
    expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'error' })

    finishClose({ success: true })
    await vi.waitFor(() => expect(unsubscribe).toHaveBeenCalledOnce())
  })

  test('tab removal closes the backend session before cancelling its watch', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockReturnValue(unsubscribe)
    let finishClose!: (value: { success: boolean }) => void
    mockClient.closeExecSession.mockReturnValue(new Promise(resolve => { finishClose = resolve }))
    const store = useExecSessionStore()

    await store.ensureSession('tab', resource, '/bin/sh')
    const pending = store.destroySession('tab')
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('ready', expect.any(AbortSignal))
    expect(unsubscribe).not.toHaveBeenCalled()
    expect(store.getSession('tab')).toBeUndefined()

    finishClose({ success: true })
    await pending
    expect(unsubscribe).toHaveBeenCalledOnce()
  })

  test('destroy during pending Create closes the late server session without reviving the tab', async () => {
    let resolveCreate!: (value: { sessionId: string; status: 'READY' }) => void
    mockClient.createExecSession.mockReturnValue(new Promise(resolve => { resolveCreate = resolve }))
    const store = useExecSessionStore()

    const pending = store.ensureSession('tab', resource, '/bin/sh')
    await store.destroySession('tab')
    resolveCreate({ sessionId: 'late', status: 'READY' })

    expect(await pending).toBeNull()
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('late', expect.any(AbortSignal))
    expect(mockClient.watchExecOutput).not.toHaveBeenCalled()
    expect(store.getSession('tab')).toBeUndefined()
  })

  test('explicit Disconnect during pending Create keeps the tab Idle', async () => {
    let resolveCreate!: (value: { sessionId: string; status: 'READY' }) => void
    mockClient.createExecSession.mockReturnValue(new Promise(resolve => { resolveCreate = resolve }))
    const store = useExecSessionStore()

    const pending = store.ensureSession('tab', resource, '/bin/sh')
    await store.disconnectSession('tab')
    resolveCreate({ sessionId: 'late', status: 'READY' })

    expect(await pending).toBeNull()
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('late', expect.any(AbortSignal))
    expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'idle' })
  })

  test('explicit Disconnect reports a resolved unsuccessful Close', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'ready', status: 'READY' })
    mockClient.watchExecOutput.mockReturnValue(vi.fn())
    mockClient.closeExecSession.mockResolvedValue({ success: false, message: 'stop failed' })
    const store = useExecSessionStore()
    const write = vi.fn()
    const error = vi.spyOn(console, 'error').mockImplementation(() => {})

    try {
      await store.ensureSession('tab', resource, '/bin/sh')
      await store.disconnectSession('tab', write)
      expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'error', error: 'stop failed' })
      expect(write).toHaveBeenCalledWith('\r\n[Disconnect failed: stop failed]\r\n')
    } finally {
      error.mockRestore()
    }
  })

  test('duplicate bash exit triggers one fallback and destroy closes its late replacement', async () => {
    let resolveReplacement!: (value: { sessionId: string; status: 'READY' }) => void
    mockClient.createExecSession
      .mockResolvedValueOnce({ sessionId: 'bash', status: 'READY' })
      .mockImplementationOnce(() => new Promise(resolve => { resolveReplacement = resolve }))
    let onOutput!: (output: { exit: { exitCode: number } }) => void
    mockClient.watchExecOutput.mockImplementation((_sessionId, callback) => {
      onOutput = callback
      return vi.fn()
    })
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })
    await store.ensureSession('tab', resource, '/bin/bash')

    onOutput({ exit: { exitCode: 127 } })
    onOutput({ exit: { exitCode: 127 } })
    await vi.waitFor(() => expect(mockClient.createExecSession).toHaveBeenCalledTimes(2))
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('bash', expect.any(AbortSignal))
    expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'connecting' })

    await store.destroySession('tab')
    resolveReplacement({ sessionId: 'replacement', status: 'READY' })
    await vi.waitFor(() => expect(mockClient.closeExecSession).toHaveBeenCalledWith('replacement', expect.any(AbortSignal)))
    expect(mockClient.watchExecOutput).toHaveBeenCalledTimes(1)
    expect(store.getSession('tab')).toBeUndefined()
  })

  test('shell fallback closes the old session before cancelling its watch', async () => {
    mockClient.createExecSession
      .mockResolvedValueOnce({ sessionId: 'bash', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'sh', status: 'READY' })
    let onOutput!: (output: { exit: { exitCode: number } }) => void
    const unsubscribe = vi.fn()
    mockClient.watchExecOutput.mockImplementation((_sessionId, callback) => {
      onOutput = callback
      return unsubscribe
    })
    let finishClose!: (value: { success: boolean }) => void
    mockClient.closeExecSession.mockReturnValueOnce(new Promise(resolve => { finishClose = resolve }))
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })

    await store.ensureSession('tab', resource, '/bin/bash')
    onOutput({ exit: { exitCode: 127 } })
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('bash', expect.any(AbortSignal))
    expect(unsubscribe).not.toHaveBeenCalled()

    finishClose({ success: true })
    await vi.waitFor(() => expect(store.getSession('tab')).toMatchObject({ sessionId: 'sh', status: 'connected' }))
    expect(unsubscribe).toHaveBeenCalledOnce()
  })

  test('fallback Close failure clears the old session instead of leaving a false Connected state', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'bash', status: 'READY' })
    mockClient.closeExecSession.mockRejectedValue(new Error('transport unavailable'))
    let onOutput!: (output: { exit: { exitCode: number } }) => void
    mockClient.watchExecOutput.mockImplementation((_sessionId, callback) => {
      onOutput = callback
      return vi.fn()
    })
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })
    await store.ensureSession('tab', resource, '/bin/bash')

    onOutput({ exit: { exitCode: 127 } })
    await vi.waitFor(() => expect(store.getSession('tab')).toMatchObject({
      sessionId: '', status: 'error', shell: '/bin/sh',
    }))
    expect(mockClient.createExecSession).toHaveBeenCalledTimes(1)
    expect(mockClient.closeExecSession).toHaveBeenCalledWith('bash', expect.any(AbortSignal))
  })

  test('fallback does not create a second shell when Close resolves unsuccessful', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'bash', status: 'READY' })
    mockClient.closeExecSession.mockResolvedValue({ success: false, message: 'stop failed' })
    let onOutput!: (output: { exit: { exitCode: number } }) => void
    mockClient.watchExecOutput.mockImplementation((_sessionId, callback) => {
      onOutput = callback
      return vi.fn()
    })
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })
    await store.ensureSession('tab', resource, '/bin/bash')

    onOutput({ exit: { exitCode: 127 } })
    await vi.waitFor(() => expect(store.getSession('tab')).toMatchObject({
      sessionId: '', status: 'error', shell: '/bin/sh', error: 'stop failed',
    }))
    expect(mockClient.createExecSession).toHaveBeenCalledTimes(1)
  })

  test('unsuccessful cleanup Close is reported without reviving an unclaimed session', async () => {
    mockClient.createExecSession.mockResolvedValue({ sessionId: 'unclaimed', status: 'READY' })
    mockClient.watchExecOutput.mockImplementation(() => {
      throw new Error('watch could not start')
    })
    mockClient.closeExecSession.mockResolvedValue({ success: false, message: 'stop failed' })
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const store = useExecSessionStore()

    try {
      expect(await store.ensureSession('tab', resource, '/bin/sh')).toBeNull()
      expect(warn).toHaveBeenCalledWith(
        '[ExecSessionStore] Unclaimed exec session was not closed:', 'stop failed',
      )
      expect(store.getSession('tab')).toMatchObject({ sessionId: '', status: 'error' })
    } finally {
      warn.mockRestore()
    }
  })

  test('a fallback watch that cannot start closes the replacement without exposing its ID', async () => {
    mockClient.createExecSession
      .mockResolvedValueOnce({ sessionId: 'bash', status: 'READY' })
      .mockResolvedValueOnce({ sessionId: 'replacement', status: 'READY' })
    let onOutput!: (output: { exit: { exitCode: number } }) => void
    mockClient.watchExecOutput
      .mockImplementationOnce((_sessionId, callback) => {
        onOutput = callback
        return vi.fn()
      })
      .mockImplementationOnce(() => {
        throw new Error('watch could not start')
      })
    const store = useExecSessionStore()
    store.attach('tab', { onData: vi.fn() })
    await store.ensureSession('tab', resource, '/bin/bash')

    onOutput({ exit: { exitCode: 127 } })
    await vi.waitFor(() => expect(store.getSession('tab')).toMatchObject({
      sessionId: '', status: 'error', shell: '/bin/sh',
    }))
    expect(mockClient.closeExecSession.mock.calls).toEqual([
      ['bash', expect.any(AbortSignal)],
      ['replacement', expect.any(AbortSignal)],
    ])
  })
})
