/**
 * useAgeTick - Singleton reactive clock for age cell rendering
 *
 * Provides shared `now` ref (Date.now()) ticking every 2s.
 * Ref-counting via onMounted/onUnmounted: interval starts on first
 * subscriber, stops when last one unmounts. No manual subscribe needed.
 *
 * Usage: const { now } = useAgeTick()  // in <script setup>
 */
import { ref, onMounted, onUnmounted, type Ref } from 'vue'

const TICK_INTERVAL = 2000

const now = ref(Date.now())
let subscriberCount = 0
let intervalId: ReturnType<typeof setInterval> | null = null

function start(): void {
  subscriberCount++
  if (subscriberCount === 1) {
    now.value = Date.now()
    intervalId = setInterval(() => { now.value = Date.now() }, TICK_INTERVAL)
  }
}

function stop(): void {
  subscriberCount--
  if (subscriberCount <= 0) {
    subscriberCount = 0
    if (intervalId !== null) {
      clearInterval(intervalId)
      intervalId = null
    }
  }
}

export function useAgeTick(): { now: Readonly<Ref<number>> } {
  onMounted(start)
  onUnmounted(stop)
  return { now }
}

/** @internal Test-only: reset singleton state between tests */
export function _resetAgeTick(): void {
  if (intervalId !== null) clearInterval(intervalId)
  intervalId = null
  subscriberCount = 0
  now.value = Date.now()
}
