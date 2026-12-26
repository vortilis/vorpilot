/**
 * TopologyEdge - Custom edge for Vue Flow: a curve with, when the NetworkPolicies
 * limit who gets in, what they say about it (lib/topologyEdges.ts).
 */
<script setup lang="ts">
import { computed } from 'vue'
import { BaseEdge, EdgeLabelRenderer, getBezierPath, type EdgeProps } from '@vue-flow/core'
import { pointOfCurve, type EdgeNote, type EdgeTone } from '../../lib/topologyEdges'

defineOptions({ inheritAttrs: false })

const NOTE_CLASSES: Record<EdgeTone, string> = {
  closed: 'border-destructive text-destructive',
  limited: 'border-status-warning text-foreground',
  allowed: 'border-status-success text-foreground',
}

const props = defineProps<EdgeProps<{ note?: EdgeNote; place?: number }>>()

const path = computed(() => getBezierPath(props))
const noteAt = computed(() => pointOfCurve(path.value[0], props.data?.place ?? 0.5))
</script>

<template>
  <BaseEdge :id="id" :path="path[0]" :style="style" />
  <EdgeLabelRenderer v-if="data?.note">
    <div
      class="nodrag nopan pointer-events-auto absolute max-w-[230px] rounded-md hover:z-10 border bg-card px-2 py-1 text-xs shadow-xs"
      :class="NOTE_CLASSES[data.note.tone]"
      :style="{ transform: `translate(-50%, -50%) translate(${noteAt.x}px, ${noteAt.y}px)` }"
      :title="data.note.title"
    >
      <div v-for="line in data.note.lines" :key="line" class="truncate">{{ line }}</div>
    </div>
  </EdgeLabelRenderer>
</template>
