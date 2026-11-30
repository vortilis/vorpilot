// Stub for web builds where Wails runtime is not available
// These functions are no-ops or fallbacks in web mode
// vite.config swaps this module in for the whole Wails runtime when VITE_PLATFORM=web:
// a runtime function imported through that path must exist here, or the web build fails.

export function EventsOn(_event: string, _callback: (...args: unknown[]) => void): void {
  console.warn('EventsOn called in web mode - using gRPC-Web adapter instead')
}

export function EventsOff(_event: string): void {
  console.warn('EventsOff called in web mode - using gRPC-Web adapter instead')
}

export function EventsOnce(_event: string, _callback: (...args: unknown[]) => void): void {
  console.warn('EventsOnce called in web mode - using gRPC-Web adapter instead')
}

export function EventsOnMultiple(_event: string, _callback: (...args: unknown[]) => void, _maxCallbacks: number): void {
  console.warn('EventsOnMultiple called in web mode - using gRPC-Web adapter instead')
}

export function EventsEmit(_event: string, ..._data: unknown[]): void {
  console.warn('EventsEmit called in web mode - using gRPC-Web adapter instead')
}

export function BrowserOpenURL(url: string): void {
  window.open(url, '_blank')
}

/** Never reached in the browser (copyToClipboard calls it on Desktop only). */
export function ClipboardSetText(_text: string): Promise<boolean> {
  return Promise.resolve(false)
}
