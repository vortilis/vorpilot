/**
 * useCloudJob — follows one wizard job: listens to its channel
 * ("cloud:job:<id>"), then reads its snapshot, and keeps the snapshot current
 * with each newer event (cloudModel.applyJobEvent). Events that come before
 * the snapshot wait for it, then those newer than it are applied; so nothing
 * between the subscription and the read is lost or applied twice.
 *
 * The id may change (a new job) or become '' (none): the old channel is left
 * first. A job Go no longer holds (closed, expired, replaced by the next one)
 * leaves its channel too and is reported as gone; the last snapshot is the
 * caller's to keep. Everything is left when the caller's scope ends.
 *
 * The runtime is imported by its exact relative path: the web build swaps
 * that path for a stub, and the wizard never runs there.
 */
import { onScopeDispose, watch, type WatchSource } from 'vue'
import { EventsOn } from '../../../wailsjs/runtime/runtime'
import { GetCloudJob } from '../../../wailsjs/go/backend/ScoutBackend'
import type { backend } from '../../../wailsjs/go/models'
import { applyJobEvent, parseCloudError, type CloudJobEvent } from './cloudModel'

export interface CloudJobFollower {
  /** A snapshot read or brought up to date. */
  onSnapshot: (snapshot: backend.CloudJobSnapshot) => void
  /** Go no longer holds the job. */
  onGone?: () => void
  /** The snapshot could not be read for another reason. */
  onError?: (message: string) => void
}

export function useCloudJob(id: WatchSource<string>, follower: CloudJobFollower): void {
  let off: (() => void) | null = null
  // Each follow gets a number: answers of an earlier one are dropped.
  let generation = 0

  function leave(): void {
    generation++
    off?.()
    off = null
  }

  function follow(jobId: string): void {
    leave()
    if (!jobId) return
    const current = generation
    let snapshot: backend.CloudJobSnapshot | null = null
    const early: CloudJobEvent[] = []
    const unsubscribe = EventsOn(`cloud:job:${jobId}`, (event: CloudJobEvent) => {
      if (current !== generation) return
      if (!snapshot) {
        early.push(event)
        return
      }
      const next = applyJobEvent(snapshot, event)
      if (next !== snapshot) {
        snapshot = next
        follower.onSnapshot(next)
      }
    })
    off = typeof unsubscribe === 'function' ? unsubscribe : null
    GetCloudJob(jobId).then((read) => {
      if (current !== generation) return
      snapshot = early.reduce(applyJobEvent, read)
      early.length = 0
      follower.onSnapshot(snapshot)
    }).catch((error) => {
      if (current !== generation) return
      const { code, message } = parseCloudError(error)
      leave()
      if (code === 'no-job') follower.onGone?.()
      else follower.onError?.(message)
    })
  }

  watch(id, follow, { immediate: true })
  onScopeDispose(leave)
}
