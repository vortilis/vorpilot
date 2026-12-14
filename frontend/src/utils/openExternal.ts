/**
 * openExternal - opens a page outside the app: in the system browser on
 * Desktop (the webview would otherwise navigate away from the app), in a new
 * tab in the browser. Only http(s) pages; anything else is ignored.
 */
import { BrowserOpenURL } from '../../wailsjs/runtime/runtime'

function isDesktop(): boolean {
  return typeof window !== 'undefined' && 'go' in window
}

export function openExternal(url: string): void {
  if (!/^https?:\/\//.test(url)) return
  if (isDesktop()) {
    BrowserOpenURL(url)
    return
  }
  window.open(url, '_blank', 'noopener,noreferrer')
}
