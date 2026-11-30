/**
 * adapter-utils.sanitizeFileError.test.ts — user-facing file-operation errors.
 *
 * Shell stderr ("Permission denied", busybox "nonexistent directory") maps to
 * the same messages as the API's lowercase texts; write failures name the
 * cause; unknown texts stay generic.
 */
import { describe, test, expect } from 'vitest'
import { sanitizeFileError } from '../adapter-utils'

describe('sanitizeFileError', () => {
  test.each([
    ["sh: can't create /ro/a: Permission denied (exit code 1)", 'Cannot upload file: permission denied'],
    ['permission denied', 'Cannot upload file: permission denied'],
    ["sh: can't create /nope/a: nonexistent directory (exit code 2)", 'Cannot upload file: file or directory not found'],
    ['sh: /nope/a: No such file or directory (exit code 1)', 'Cannot upload file: file or directory not found'],
    ["sh: can't create /a: Read-only file system (exit code 1)", 'Cannot upload file: read-only file system'],
    ['cat: write error: No space left on device (exit code 1)', 'Cannot upload file: no space left on device'],
    ['exit code 3', 'Operation failed (exit code 3)'],
    ['something internal', 'Failed to upload file'],
  ])('%s', (raw, expected) => {
    expect(sanitizeFileError(new Error(raw), 'upload file').message).toBe(expected)
  })
})
