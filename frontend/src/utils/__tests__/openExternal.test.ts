/**
 * openExternal.test.ts — a page opens in the system browser on Desktop and in
 * a new tab in the browser; anything but http(s) opens nowhere.
 */
import { afterEach, describe, expect, it, vi } from 'vitest'

const BrowserOpenURL = vi.fn()
vi.mock('../../../wailsjs/runtime/runtime', () => ({ BrowserOpenURL: (url: string) => BrowserOpenURL(url) }))

import { openExternal } from '../openExternal'

describe('openExternal', () => {
  afterEach(() => {
    delete (window as unknown as { go?: unknown }).go
    vi.restoreAllMocks()
    BrowserOpenURL.mockClear()
  })

  it('opens a new tab in the browser', () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    openExternal('https://cert-manager.io/docs/releases/')
    expect(open).toHaveBeenCalledWith('https://cert-manager.io/docs/releases/', '_blank', 'noopener,noreferrer')
    expect(BrowserOpenURL).not.toHaveBeenCalled()
  })

  it('opens the system browser on Desktop', () => {
    (window as unknown as { go: unknown }).go = {}
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    openExternal('https://cert-manager.io/docs/releases/')
    expect(BrowserOpenURL).toHaveBeenCalledWith('https://cert-manager.io/docs/releases/')
    expect(open).not.toHaveBeenCalled()
  })

  it('opens nothing but http(s)', () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    openExternal('javascript:alert(1)')
    openExternal('file:///etc/passwd')
    expect(open).not.toHaveBeenCalled()
    expect(BrowserOpenURL).not.toHaveBeenCalled()
  })
})
