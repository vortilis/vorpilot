// debugLogger.ts - Frontend log capture for debug builds
//
// Overrides console.log/warn/error/debug/info to forward output to Go backend
// via WriteLog Wails binding. Also captures window.onerror and
// unhandledrejection events.
//
// Activated only when VITE_DEBUG_BUILD=true (build-time env var).
// In normal builds, initDebugLogger() is a no-op.
//
// Uses dynamic import for WriteLog to avoid breaking web builds
// (wailsjs bindings are not available in web mode). Output produced before that
// import resolves is queued rather than dropped -- see pendingLogs.

/** Cached reference to WriteLog binding, loaded on first use */
let writeLogFn: ((level: string, message: string) => void) | null = null

/**
 * Output produced before the WriteLog binding finishes loading.
 *
 * The binding arrives through a dynamic import, so there is a window at the very
 * start of the entry module during which every forwarded line would be dropped
 * on the floor. That window covers exactly the earliest and most interesting
 * output of a launch — the first startup-trace probes among it. Bounded, because
 * in a web build the import never resolves and this would otherwise grow without
 * limit (`sinkUnavailable` shuts it down for good in that case).
 */
const pendingLogs: Array<[string, string]> = []
const maxPendingLogs = 500
let sinkUnavailable = false

/**
 * Initialize debug logger -- overrides console methods to forward to Go.
 * No-op if VITE_DEBUG_BUILD is not set.
 */
export function initDebugLogger(): void {
  if (!import.meta.env.VITE_DEBUG_BUILD) {
    return
  }

  // Load WriteLog binding asynchronously (dynamic import for web build safety)
  import('../../wailsjs/go/backend/ScoutBackend').then((mod) => {
    writeLogFn = mod.WriteLog
    const queued = pendingLogs.splice(0, pendingLogs.length)
    for (const [level, message] of queued) {
      safeWriteLog(level, message)
    }
  }).catch(() => {
    // Web build or binding not available -- silently degrade, and stop
    // buffering for a sink that is never going to arrive.
    sinkUnavailable = true
    pendingLogs.length = 0
  })

  const originalLog = console.log
  const originalWarn = console.warn
  const originalError = console.error
  const originalDebug = console.debug
  const originalInfo = console.info

  console.log = (...args: unknown[]) => {
    originalLog.apply(console, args)
    safeWriteLog('LOG', formatArgs(args))
  }

  console.warn = (...args: unknown[]) => {
    originalWarn.apply(console, args)
    safeWriteLog('WARN', formatArgs(args))
  }

  console.error = (...args: unknown[]) => {
    originalError.apply(console, args)
    safeWriteLog('ERROR', formatArgs(args))
  }

  console.debug = (...args: unknown[]) => {
    originalDebug.apply(console, args)
    safeWriteLog('DEBUG', formatArgs(args))
  }

  console.info = (...args: unknown[]) => {
    originalInfo.apply(console, args)
    safeWriteLog('INFO', formatArgs(args))
  }

  // Capture unhandled errors -- chain with any existing handler
  const previousOnError = window.onerror
  window.onerror = (message, source, lineno, colno, error) => {
    const msg = `${message} at ${source}:${lineno}:${colno}`
    safeWriteLog('UNCAUGHT', error?.stack || msg)
    // Chain to previous handler if any
    if (typeof previousOnError === 'function') {
      return previousOnError(message, source, lineno, colno, error)
    }
    return false // don't suppress default handling
  }

  window.addEventListener('unhandledrejection', (event: PromiseRejectionEvent) => {
    const reason = event.reason
    const msg = reason instanceof Error ? reason.stack || reason.message : String(reason)
    safeWriteLog('UNHANDLED_REJECTION', msg)
  })

  originalLog('[DebugLogger] Frontend log capture active')
}

/** Format console arguments to a single string. Exported for unit testing. */
export function formatArgs(args: unknown[]): string {
  return args
    .map((arg) => {
      if (typeof arg === 'string') return arg
      try {
        return JSON.stringify(arg)
      } catch {
        return String(arg)
      }
    })
    .join(' ')
}

/** Call WriteLog binding, swallowing errors to avoid infinite recursion */
function safeWriteLog(level: string, message: string): void {
  if (!writeLogFn) {
    if (!sinkUnavailable && pendingLogs.length < maxPendingLogs) {
      pendingLogs.push([level, message])
    }
    return
  }
  try {
    writeLogFn(level, message)
  } catch {
    // Silently ignore -- cannot log logging errors
  }
}
