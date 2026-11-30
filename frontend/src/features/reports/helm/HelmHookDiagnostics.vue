<!--
  HelmHookDiagnostics — a hook's recent events and the tail of its logs, under
  its row on the Failure tab, so the reason a hook failed reads where the
  failure is. A Job hook's logs come from its pods (terminated ones included),
  a Pod hook's from the pod. Both streams open when the block mounts (the row
  is expanded) and close when it unmounts; only the last lines are kept. A
  hook deleted by its policy has no pod left: the events usually remain.
-->
<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import type { EventEntry, LogEntry } from '@/services/adapters/types-sessions'
import type { HelmHook } from '@/services/adapters/types-helm'

const props = defineProps<{ cluster: string; hook: HelmHook }>()

/** Kept for display. */
const EVENT_LIMIT = 10
const LOG_LIMIT = 50

const client = useScoutClient()
const events = ref<EventEntry[]>([])
const logs = ref<string[]>([])
const logsEnded = ref(false)
const stops: Array<() => void> = []

onMounted(() => {
  const { hook } = props
  const namespace = hook.namespace
  const resourceType = hook.kind === 'Job' ? 'batch.jobs' : 'pods'
  if (client.watchResourceEvents) {
    stops.push(client.watchResourceEvents(
      { clusterId: props.cluster, namespace, resourceType, resourceName: hook.name },
      entry => {
        if (entry.streamEventType && entry.streamEventType !== 'EVENT') return
        events.value = [...events.value, entry].slice(-EVENT_LIMIT)
      },
    ))
  }
  const onLog = (entry: LogEntry) => {
    if (entry.eventType && entry.eventType !== 'LOG') return
    const prefix = entry.podName && hook.kind === 'Job' ? `[${entry.podName}] ` : ''
    logs.value = [...logs.value, prefix + entry.message].slice(-LOG_LIMIT)
  }
  const onEnd = () => { logsEnded.value = true }
  if (hook.kind === 'Job' && client.watchControllerLogs) {
    stops.push(client.watchControllerLogs({
      clusterId: props.cluster, namespace, controllerType: 'Job', controllerName: hook.name,
      tailLines: LOG_LIMIT, follow: false, timestamps: false, includeTerminated: true,
    }, onLog, onEnd))
  } else if (hook.kind === 'Pod' && client.watchPodLogs) {
    stops.push(client.watchPodLogs({
      clusterId: props.cluster, namespace, podName: hook.name, tailLines: LOG_LIMIT, follow: false, timestamps: false,
    }, onLog, onEnd))
  }
})

onUnmounted(() => {
  stops.forEach(stop => stop())
  stops.length = 0
})
</script>

<template>
  <div class="space-y-2 py-2 text-xs" data-testid="helm-hook-diagnostics">
    <div>
      <p class="text-muted-foreground mb-1">Events</p>
      <p v-if="events.length === 0" class="text-muted-foreground">No events.</p>
      <ul v-else class="space-y-0.5">
        <li v-for="(event, i) in events" :key="event.uid ?? i" class="break-words">
          <span :class="event.type === 'Warning' ? 'text-status-warning' : 'text-muted-foreground'">{{ event.reason }}</span>
          {{ event.message }}<span v-if="event.count > 1" class="text-muted-foreground"> ×{{ event.count }}</span>
        </li>
      </ul>
    </div>
    <div>
      <p class="text-muted-foreground mb-1">Logs (last {{ LOG_LIMIT }} lines)</p>
      <pre v-if="logs.length" class="max-h-48 overflow-auto rounded-sm bg-muted/50 p-2 font-mono whitespace-pre-wrap break-all">{{ logs.join('\n') }}</pre>
      <p v-else class="text-muted-foreground">{{ logsEnded ? 'No logs: the pod is gone or wrote nothing.' : 'Reading…' }}</p>
    </div>
  </div>
</template>
