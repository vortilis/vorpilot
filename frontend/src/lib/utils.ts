import type { ClassValue } from "clsx"
import { clsx } from "clsx"
import { twMerge } from "tailwind-merge"

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

// Used by both ShellPanel and ExecPanel onBinary handlers.
// xterm.js onBinary provides a string where each char's code point is a raw byte value.
// TextEncoder would corrupt these (UTF-8 re-encoding). This preserves exact byte values
// using latin1/binary semantics, matching Tabby's Buffer.from(data, 'binary').

/**
 * Convert xterm.js onBinary string to Uint8Array using binary/latin1 encoding.
 * Each character's low byte is taken as-is, preserving raw byte values.
 */
export function binaryStringToBytes(data: string): Uint8Array {
  const bytes = new Uint8Array(data.length)
  for (let i = 0; i < data.length; i++) {
    bytes[i] = data.charCodeAt(i) & 0xff
  }
  return bytes
}
