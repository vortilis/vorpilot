/**
 * Shared localStorage mock for tests that need storage behavior.
 *
 * Usage: import and call setupLocalStorageMock() in the test file's
 * top-level scope. Call clearStorage() in beforeEach to reset state.
 *
 * The `storage` Map is also exported for tests that need to inspect
 * or pre-populate raw storage values (e.g., storage.set('key', 'val')).
 */

export const storage = new Map<string, string>()

export const localStorageMock = {
  getItem: (key: string) => storage.get(key) ?? null,
  setItem: (key: string, value: string) => storage.set(key, value),
  removeItem: (key: string) => storage.delete(key),
  clear: () => storage.clear(),
}

/** Install the localStorage mock on globalThis. Call at file top level. */
export function setupLocalStorageMock(): void {
  Object.defineProperty(globalThis, 'localStorage', { value: localStorageMock, writable: true })
}

/** Clear all stored values. Call in beforeEach. */
export function clearStorage(): void {
  storage.clear()
}
