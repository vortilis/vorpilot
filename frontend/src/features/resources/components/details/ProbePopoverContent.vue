<template>
  <!--
    ProbePopoverContent — Shared popover body for probe chip popovers.
    Used by ContainerCard and TemplateContainerCard.
  -->
  <div class="probe-popover">
    <p class="probe-popover-title">{{ label }}</p>
    <div class="probe-popover-grid">
      <span class="probe-popover-label">Handler</span>
      <span class="probe-popover-value">{{ probe.type }}</span>
      <span class="probe-popover-label">Target</span>
      <span class="probe-popover-value">{{ probe.target }}</span>
      <template v-if="probe.initialDelaySeconds !== undefined">
        <span class="probe-popover-label">Delay</span>
        <span class="probe-popover-value">{{ probe.initialDelaySeconds }}s</span>
      </template>
      <template v-if="probe.periodSeconds !== undefined">
        <span class="probe-popover-label">Interval</span>
        <span class="probe-popover-value">{{ probe.periodSeconds }}s</span>
      </template>
      <template v-if="probe.timeoutSeconds !== undefined">
        <span class="probe-popover-label">Timeout</span>
        <span class="probe-popover-value">{{ probe.timeoutSeconds }}s</span>
      </template>
      <template v-if="probe.failureThreshold !== undefined">
        <span class="probe-popover-label">Failure</span>
        <span class="probe-popover-value">{{ probe.failureThreshold }}</span>
      </template>
      <template v-if="probe.successThreshold !== undefined">
        <span class="probe-popover-label">Success</span>
        <span class="probe-popover-value">{{ probe.successThreshold }}</span>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * ProbePopoverContent — Shared popover body for K8s container probe details.
 * Renders handler type, target, and timing configuration in a grid layout.
 * Used by both ContainerCard.vue and TemplateContainerCard.vue.
 */
import type { ProbeInfo } from '@/utils/parseContainerStatus'

defineProps<{
  label: string
  probe: ProbeInfo
}>()
</script>
