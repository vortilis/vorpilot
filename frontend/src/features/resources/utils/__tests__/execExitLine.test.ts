/**
 * execExitLine: the exit code, with Scout's message only when it tells more
 * than the code; a session Scout closed shows only why.
 */
import { describe, expect, test } from 'vitest'
import { execExitLine } from '../execExitLine'

describe('execExitLine', () => {
  test('a plain exit shows only the code', () => {
    expect(execExitLine({ exitCode: 0, reason: 'NORMAL', message: 'Process exited normally' }))
      .toBe('\r\n[Process exited with code 0]\r\n')
    expect(execExitLine({ exitCode: 3, reason: 'NORMAL', message: 'Process exited with non-zero code 3' }))
      .toBe('\r\n[Process exited with code 3]\r\n')
  })

  test('a kill, an OOM or a deleted pod adds the reason', () => {
    expect(execExitLine({ exitCode: 137, reason: 'OOM', message: 'Container was OOMKilled (out of memory)' }))
      .toBe('\r\n[Process exited with code 137: Container was OOMKilled (out of memory)]\r\n')
    expect(execExitLine({ exitCode: 1, reason: 'POD_DELETED', message: 'Pod was deleted (exit code 1)' }))
      .toBe('\r\n[Process exited with code 1: Pod was deleted (exit code 1)]\r\n')
  })

  test('no message, no reason text', () => {
    expect(execExitLine({ exitCode: 143, reason: 'SIGNAL' })).toBe('\r\n[Process exited with code 143]\r\n')
  })

  test('a session Scout closed shows why, not the code its shell answered the close with', () => {
    expect(execExitLine({ exitCode: 130, reason: 'SESSION_CLOSED', message: 'Session closed after 30 minutes without activity' }))
      .toBe('\r\n[Session closed after 30 minutes without activity]\r\n')
    expect(execExitLine({ exitCode: 130, reason: 'SESSION_CLOSED' })).toBe('\r\n[Session closed]\r\n')
  })
})
