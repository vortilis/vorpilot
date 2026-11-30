/**
 * subscriptionDebugStore - Dev-only store for subscription debugging
 *
 * DEV ONLY: Tree-shaken in production build via conditional export.
 *
 * Provides:
 * - Subscription tracking (active, status, generation)
 * - Event logging with ring buffer
 * - Health monitoring
 * - Modal state for debug UI
 *
 * Usage:
 *   const debug = useSubscriptionDebugStore()
 *   debug.reportSubscribe(key, generation, source, clusterId)
 *   debug.toggle() // Open/close modal
 */
import { defineStore } from 'pinia'
import { ref, computed, shallowRef } from 'vue'

export type SubscriptionStatus = 'connecting' | 'syncing' | 'streaming' | 'error' | 'closed'
export type SubscriptionSource = 'resourceData' | 'discovery' | 'clusters' | 'nodeMetrics' | 'logs'

// Event log entry for ring buffer
export interface EventLogEntry {
  id: number
  timestamp: Date
  source: string       // subscription key
  eventType: string    // ADDED, MODIFIED, DELETED, BULK_SYNC_END, etc.
  details: string      // Human-readable details
  generation: number
  clusterId: string
}

// Ring buffer configuration
const EVENT_LOG_MAX_SIZE = 2000

// Health monitoring configuration
const EVENT_RATE_WINDOW_MS = 5000  // Calculate rate over 5 seconds
const MAX_EVENT_TIMESTAMPS = 1000  // Prevent memory leak

// Closed subscription retention
const CLOSED_SUBSCRIPTION_RETENTION_MS = 300_000  // 5 minutes

export type HealthLevel = 'ok' | 'warning' | 'error'

export interface HealthStatus {
  subscriptions: { active: number; status: HealthLevel }
  eventRate: { perSecond: number; status: HealthLevel; message?: string }
  handlers: { total: number; expected: number; status: HealthLevel; message?: string }
  reconnects: { attempts: number; status: HealthLevel }
}

export interface SubscriptionInfo {
  key: string
  status: SubscriptionStatus
  generation: number
  createdAt: Date
  eventCount: number
  lastEventAt: Date | null
  source: SubscriptionSource
  clusterId: string
  // Zombie detection - initialized with defaults in reportSubscribe
  isZombie: boolean
  zombieReason?: string
  // History tracking - when subscription was closed (null = active)
  closedAt: Date | null
}

// Stale events tracking
export interface StaleEventInfo {
  count: number
  lastSeen: Date
  subscriptionKey: string
  generationMismatch: [number, number] // [eventGeneration, currentGeneration]
}

export const useSubscriptionDebugStore = import.meta.env.DEV
  ? defineStore('subscriptionDebug', () => {
      // Modal state
      const isOpen = ref(false)
      const activeTab = ref<'subscriptions' | 'cache' | 'events' | 'handlers' | 'informers' | 'backend-subs'>('subscriptions')

      // Subscriptions
      const subscriptions = ref<Map<string, SubscriptionInfo>>(new Map())

      // Event type filter for Events tab
      const eventTypeFilter = ref<string>('ALL')

      // Computed
      const subscriptionsList = computed(() =>
        Array.from(subscriptions.value.values())
          .sort((a, b) => b.createdAt.getTime() - a.createdAt.getTime())
      )

      /** Unique event types seen in the log (for filter dropdown) */
      const eventTypes = computed(() => {
        const types = new Set<string>()
        for (const e of eventLog.value) {
          types.add(e.eventType)
        }
        return ['ALL', ...Array.from(types).sort()]
      })

      /** Filtered event log based on eventTypeFilter */
      const filteredEventLog = computed(() => {
        const filter = eventTypeFilter.value
        if (filter === 'ALL') return eventLog.value
        return eventLog.value.filter(e => e.eventType === filter)
      })

      // Actions
      function open() { isOpen.value = true }
      function close() { isOpen.value = false }
      function toggle() { isOpen.value = !isOpen.value }

      function reportSubscribe(
        key: string,
        generation: number,
        source: SubscriptionSource,
        clusterId: string
      ): void {
        subscriptions.value.set(key, {
          key,
          status: 'connecting',
          generation,
          createdAt: new Date(),
          eventCount: 0,
          lastEventAt: null,
          source,
          clusterId,
          // Zombie detection defaults
          isZombie: false,
          zombieReason: undefined,
          // History tracking
          closedAt: null,
        })
      }

      function reportUnsubscribe(key: string): void {
        subscriptions.value.delete(key)
      }

      function reportSubscriptionStatus(key: string, status: SubscriptionStatus): void {
        const sub = subscriptions.value.get(key)
        if (sub) sub.status = status
      }

      // Event ring buffer
      const eventLog = shallowRef<EventLogEntry[]>([])
      let eventLogNextId = 0
      const isPaused = ref(false)

      // Event rate tracking
      const eventTimestamps: number[] = []

      /**
       * Report an event to the log and update subscription stats
       */
      function reportEvent(
        source: string,
        eventType: string,
        details: string,
        generation: number,
        clusterId: string
      ): void {
        if (isPaused.value) return

        const now = Date.now()

        // Track timestamp for event rate calculation
        eventTimestamps.push(now)
        // Cleanup old timestamps to prevent memory leak
        const windowStart = now - EVENT_RATE_WINDOW_MS
        while (eventTimestamps.length > 0 && eventTimestamps[0] < windowStart) {
          eventTimestamps.shift()
        }
        while (eventTimestamps.length > MAX_EVENT_TIMESTAMPS) {
          eventTimestamps.shift()
        }

        const entry: EventLogEntry = {
          id: eventLogNextId++,
          timestamp: new Date(now),
          source,
          eventType,
          details,
          generation,
          clusterId,
        }

        // Ring buffer: add new entry, remove oldest if exceeds max
        const newLog = [...eventLog.value, entry]
        if (newLog.length > EVENT_LOG_MAX_SIZE) {
          newLog.shift()
        }
        eventLog.value = newLog

        // Update subscription event count
        const sub = subscriptions.value.get(source)
        if (sub) {
          sub.eventCount++
          sub.lastEventAt = new Date(now)
        }
      }

      function clearEventLog(): void {
        eventLog.value = []
        eventTimestamps.length = 0 // Also clear rate tracking
      }

      // Handler tracking
      const handlerCounts = ref<Map<string, number>>(new Map())

      function reportHandler(eventName: string, _action: 'register' | 'unregister', count: number): void {
        handlerCounts.value.set(eventName, count)
      }

      // Event rate computed (events per second over last 5s window)
      const eventRate = computed(() => {
        const now = Date.now()
        const windowStart = now - EVENT_RATE_WINDOW_MS
        const recentCount = eventTimestamps.filter(t => t > windowStart).length
        return Math.round((recentCount / EVENT_RATE_WINDOW_MS) * 1000)
      })

      // Health status computed
      const health = computed<HealthStatus>(() => {
        const rate = eventRate.value
        const totalHandlers = Array.from(handlerCounts.value.values()).reduce((a, b) => a + b, 0)
        const expectedHandlers = handlerCounts.value.size // 1 per event type

        // Count only non-closed subscriptions as active
        const activeCount = Array.from(subscriptions.value.values())
          .filter(s => s.status !== 'closed').length

        return {
          subscriptions: {
            active: activeCount,
            status: 'ok',
          },
          eventRate: {
            perSecond: rate,
            status: rate > 100 ? 'error' : rate > 50 ? 'warning' : 'ok',
            message: rate > 100 ? 'Very high event rate!' : undefined,
          },
          handlers: {
            total: totalHandlers,
            expected: expectedHandlers,
            status: totalHandlers > expectedHandlers ? 'error' : 'ok',
            message: totalHandlers > expectedHandlers ? 'Handler leak detected!' : undefined,
          },
          reconnects: {
            attempts: 0, // Will be updated by useResourceData integration
            status: 'ok',
          },
        }
      })

      // Overall health aggregation
      const overallHealth = computed<HealthLevel>(() => {
        const h = health.value
        if (h.eventRate.status === 'error' || h.handlers.status === 'error') return 'error'
        if (h.eventRate.status === 'warning' || h.handlers.status === 'warning') return 'warning'
        return 'ok'
      })

      // Zombie subscription tracking
      const pendingUnsubscribes = ref<Map<string, Date>>(new Map())
      const ZOMBIE_DETECTION_TIMEOUT = 5000

      function markForUnsubscribe(key: string): void {
        pendingUnsubscribes.value.set(key, new Date())

        setTimeout(() => {
          const sub = subscriptions.value.get(key)
          if (sub && pendingUnsubscribes.value.has(key)) {
            // Subscription still exists after timeout - it's a zombie!
            sub.isZombie = true
            sub.zombieReason = 'Unsubscribe timeout'
          }
          pendingUnsubscribes.value.delete(key)
        }, ZOMBIE_DETECTION_TIMEOUT)
      }

      function confirmUnsubscribe(key: string): void {
        pendingUnsubscribes.value.delete(key)

        // Mark as closed instead of delete for history tracking
        const sub = subscriptions.value.get(key)
        if (sub) {
          sub.status = 'closed'
          sub.closedAt = new Date()
          // Don't delete - keep for 300s history
        }
      }

      const zombieSubscriptions = computed(() =>
        Array.from(subscriptions.value.values()).filter(s => s.isZombie)
      )

      // Stale events tracking
      const staleEvents = ref<Map<string, StaleEventInfo>>(new Map())

      function reportStaleEvent(
        subscriptionKey: string,
        eventGeneration: number,
        currentGeneration: number
      ): void {
        const key = `${subscriptionKey}:${eventGeneration}`
        const existing = staleEvents.value.get(key)

        if (existing) {
          existing.count++
          existing.lastSeen = new Date()
        } else {
          staleEvents.value.set(key, {
            count: 1,
            lastSeen: new Date(),
            subscriptionKey,
            generationMismatch: [eventGeneration, currentGeneration],
          })
        }
      }

      const totalStaleEvents = computed(() =>
        Array.from(staleEvents.value.values()).reduce((sum, s) => sum + s.count, 0)
      )

      // Automatic cleanup
      // Module-level interval ID for HMR cleanup
      let zombieDetectorInterval: ReturnType<typeof setInterval> | null = null

      function startZombieDetector(): void {
        // Prevent duplicate intervals on HMR
        stopZombieDetector()

        zombieDetectorInterval = setInterval(() => {
          const now = Date.now()

          // Check subscriptions without events for a long time
          subscriptions.value.forEach((sub, key) => {
            if (sub.status === 'streaming' && sub.lastEventAt) {
              const silentDuration = now - sub.lastEventAt.getTime()
              if (silentDuration > 5 * 60 * 1000) { // 5 minutes
                sub.isZombie = true
                sub.zombieReason = 'No events for 5+ minutes while streaming'
              }
            }

            // Cleanup old closed subscriptions (300s retention)
            if (sub.status === 'closed' && sub.closedAt) {
              const age = now - sub.closedAt.getTime()
              if (age > CLOSED_SUBSCRIPTION_RETENTION_MS) {
                subscriptions.value.delete(key)
              }
            }
          })

          // Cleanup old stale events records
          staleEvents.value.forEach((info, key) => {
            if (now - info.lastSeen.getTime() > 60 * 1000) {
              staleEvents.value.delete(key)
            }
          })
        }, 30000) // Every 30 seconds
      }

      function stopZombieDetector(): void {
        if (zombieDetectorInterval) {
          clearInterval(zombieDetectorInterval)
          zombieDetectorInterval = null
        }
      }

      function cleanupZombies(): void {
        subscriptions.value.forEach((sub, key) => {
          if (sub.isZombie) {
            subscriptions.value.delete(key)
          }
        })
        staleEvents.value.clear()
      }

      // Start zombie detector when store is created
      startZombieDetector()

      // HMR cleanup for zombie detector
      if (import.meta.hot) {
        import.meta.hot.dispose(() => {
          stopZombieDetector()
        })
      }

      return {
        isOpen,
        activeTab,
        subscriptionsList,
        subscriptions, // For Map access
        open,
        close,
        toggle,
        reportSubscribe,
        reportUnsubscribe,
        reportSubscriptionStatus,
        // Event ring buffer
        reportEvent,
        eventLog,
        filteredEventLog,
        eventTypes,
        eventTypeFilter,
        isPaused,
        clearEventLog,
        // Health computed
        reportHandler,
        handlerCounts, // For UI in Handlers tab
        health,
        overallHealth,
        // Zombie tracking
        markForUnsubscribe,
        confirmUnsubscribe,
        zombieSubscriptions,
        // Stale events
        staleEvents,
        reportStaleEvent,
        totalStaleEvents,
        // Automatic cleanup
        cleanupZombies,
      }
    })
  : () => ({
      // Production stub (no-op) - IMPORTANT: return primitives, not objects!
      // Otherwise in template debug.isOpen returns { value: false } instead of false
      isOpen: false,
      activeTab: 'subscriptions' as const,
      subscriptionsList: [] as SubscriptionInfo[],
      subscriptions: new Map(), // For Map-access compatibility
      open: () => {},
      close: () => {},
      toggle: () => {},
      reportSubscribe: () => {},
      reportUnsubscribe: () => {},
      reportSubscriptionStatus: () => {},
      // Event ring buffer stubs
       
      reportEvent: (_source: string, _eventType: string, _details: string, _generation: number, _clusterId: string) => {},
      eventLog: [] as EventLogEntry[],
      filteredEventLog: [] as EventLogEntry[],
      eventTypes: ['ALL'] as string[],
      eventTypeFilter: 'ALL',
      isPaused: false,
      clearEventLog: () => {},
      // Health computed stubs
       
      reportHandler: (_eventName: string, _action: 'register' | 'unregister', _count: number) => {},
      handlerCounts: new Map(),
      health: {
        subscriptions: { active: 0, status: 'ok' as const },
        eventRate: { perSecond: 0, status: 'ok' as const },
        handlers: { total: 0, expected: 0, status: 'ok' as const },
        reconnects: { attempts: 0, status: 'ok' as const },
      },
      overallHealth: 'ok' as const,
      // Zombie tracking stubs
      markForUnsubscribe: () => {},
      confirmUnsubscribe: () => {},
      zombieSubscriptions: [] as SubscriptionInfo[],
      // Stale events stubs
      staleEvents: new Map() as Map<string, StaleEventInfo>,
      reportStaleEvent: () => {},
      totalStaleEvents: 0,
      // Automatic cleanup stubs
      cleanupZombies: () => {},
    })
