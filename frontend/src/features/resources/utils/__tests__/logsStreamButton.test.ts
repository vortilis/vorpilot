/**
 * logsStreamButton: Pause a live stream, Resume a paused one, Retry one that
 * ended for good.
 */
import { describe, test, expect } from 'vitest'
import { logsStreamButton } from '../logsStreamButton'

describe('logsStreamButton', () => {
  test('a live stream pauses', () => {
    expect(logsStreamButton(false, false)).toMatchObject({ label: 'Pause', restart: false })
  })

  test('a paused stream resumes', () => {
    expect(logsStreamButton(true, false)).toMatchObject({ label: 'Resume', restart: true })
  })

  test('a stream that ended for good retries', () => {
    expect(logsStreamButton(false, true)).toMatchObject({ label: 'Retry', restart: true })
  })
})
