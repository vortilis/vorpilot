/**
 * transfer-cancel.ts — cancellation of the file browser's transfers
 * (download / upload) in both adapters.
 *
 * A transfer takes an optional AbortSignal; once it fires, the adapter stops
 * the transfer and rejects with TransferCancelledError, whatever the abort's
 * reason. The caller that aborted knows why (a user's Cancel, a stall) and
 * reports it; the error only says that the transfer did not finish because
 * it was told to stop, not because it failed.
 */

/** A transfer stopped by its AbortSignal. */
export class TransferCancelledError extends Error {
  constructor() {
    super('Transfer cancelled')
    this.name = 'TransferCancelledError'
  }
}

export function isTransferCancelled(e: unknown): e is TransferCancelledError {
  return e instanceof TransferCancelledError
}

/** Throws TransferCancelledError when the signal has fired. */
export function throwIfCancelled(signal: AbortSignal | undefined): void {
  if (signal?.aborted) throw new TransferCancelledError()
}

/**
 * Settles with `promise`, or rejects with TransferCancelledError as soon as
 * the signal fires — for a wait the transfer cannot stop by itself. The
 * promise keeps running; its own result after the abort is ignored.
 */
export function untilCancelled<T>(promise: Promise<T>, signal: AbortSignal | undefined): Promise<T> {
  if (!signal) return promise
  if (signal.aborted) {
    promise.catch(() => {})
    return Promise.reject(new TransferCancelledError())
  }
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(new TransferCancelledError())
    signal.addEventListener('abort', onAbort, { once: true })
    promise.then(
      value => { signal.removeEventListener('abort', onAbort); resolve(value) },
      error => { signal.removeEventListener('abort', onAbort); reject(error) },
    )
  })
}
