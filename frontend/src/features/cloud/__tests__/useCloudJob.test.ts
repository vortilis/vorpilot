/**
 * useCloudJob.test.ts — following a job: events that come before the
 * snapshot wait for it and only the newer ones are applied; later events
 * not newer than the snapshot are dropped; a new id leaves the old channel
 * and drops the old read's answer; '' follows nothing; the end of the scope
 * leaves the channel; a job Go no longer holds is gone, another refusal an
 * error.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref, type EffectScope } from 'vue'
import { flushPromises } from '@vue/test-utils'
import type { backend } from '../../../../wailsjs/go/models'
import type { CloudJobEvent } from '../cloudModel'
import { cluster, snapshot } from './cloudFixture'

const handlers = new Map<string, (event: CloudJobEvent) => void>()
const left: string[] = []
vi.mock('../../../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, callback: (event: CloudJobEvent) => void) => {
    handlers.set(name, callback)
    return () => {
      handlers.delete(name)
      left.push(name)
    }
  },
}))
const GetCloudJob = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  GetCloudJob: (id: string) => GetCloudJob(id),
}))

const { useCloudJob } = await import('../useCloudJob')

function event(seq: number, fields: Partial<CloudJobEvent> = {}): CloudJobEvent {
  return { seq, state: 'running', units: null, clusters: null, result: null, estimateMs: -1, ...fields }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

describe('useCloudJob', () => {
  let scope: EffectScope
  const id = ref('j1')
  const snapshots: backend.CloudJobSnapshot[] = []
  const onGone = vi.fn()
  const onError = vi.fn()

  function follow(): void {
    scope = effectScope()
    scope.run(() => useCloudJob(id, { onSnapshot: s => snapshots.push(s), onGone, onError }))
  }

  beforeEach(() => {
    handlers.clear()
    left.length = 0
    snapshots.length = 0
    id.value = 'j1'
    GetCloudJob.mockReset()
    onGone.mockReset()
    onError.mockReset()
  })
  afterEach(() => scope?.stop())

  it('applies the events that came before the snapshot when they are newer', async () => {
    const read = deferred<backend.CloudJobSnapshot>()
    GetCloudJob.mockReturnValue(read.promise)
    follow()
    const emit = handlers.get('cloud:job:j1')!
    emit(event(1, { clusters: [cluster({ key: 'old' })] }))
    emit(event(3, { clusters: [cluster({ key: 'new' })] }))
    read.resolve(snapshot({ seq: 2, clusters: [cluster({ key: 'a' })] }))
    await flushPromises()
    expect(snapshots).toHaveLength(1)
    expect(snapshots[0].seq).toBe(3)
    expect(snapshots[0].clusters.map(c => c.key)).toEqual(['a', 'new'])
  })

  it('drops later events not newer than the snapshot', async () => {
    GetCloudJob.mockResolvedValue(snapshot({ seq: 5 }))
    follow()
    await flushPromises()
    const emit = handlers.get('cloud:job:j1')!
    emit(event(5, { state: 'done' }))
    emit(event(4, { state: 'done' }))
    expect(snapshots).toHaveLength(1)
    emit(event(6, { state: 'done' }))
    expect(snapshots.at(-1)?.state).toBe('done')
  })

  it('leaves the old channel for a new id and drops the old answer', async () => {
    const first = deferred<backend.CloudJobSnapshot>()
    GetCloudJob.mockReturnValueOnce(first.promise).mockResolvedValueOnce(snapshot({ id: 'j2', seq: 1 }))
    follow()
    id.value = 'j2'
    await nextTick()
    expect(left).toEqual(['cloud:job:j1'])
    first.resolve(snapshot({ id: 'j1', seq: 9 }))
    await flushPromises()
    expect(snapshots.map(s => s.id)).toEqual(['j2'])
    id.value = ''
    await nextTick()
    expect(left).toEqual(['cloud:job:j1', 'cloud:job:j2'])
    expect(GetCloudJob).toHaveBeenCalledTimes(2)
  })

  it('leaves the channel when the scope ends', async () => {
    GetCloudJob.mockResolvedValue(snapshot({}))
    follow()
    await flushPromises()
    scope.stop()
    expect(left).toEqual(['cloud:job:j1'])
  })

  it('reports a job Go no longer holds, and leaves its channel', async () => {
    GetCloudJob.mockRejectedValue(new Error('no-job: that job is no longer here'))
    follow()
    await flushPromises()
    expect(onGone).toHaveBeenCalledOnce()
    expect(onError).not.toHaveBeenCalled()
    expect(left).toEqual(['cloud:job:j1'])
  })

  it('reports another refusal as an error', async () => {
    GetCloudJob.mockRejectedValue(new Error('stopped: the app is quitting'))
    follow()
    await flushPromises()
    expect(onError).toHaveBeenCalledWith('the app is quitting')
    expect(onGone).not.toHaveBeenCalled()
  })
})
