/**
 * PermissionGroupCard - Card displaying a verb-set group with all matching resources.
 *
 * Label sits on the top border (fieldset/legend style).
 * Shows verb badges, then resource chips below.
 */
<script setup lang="ts">
import { computed } from 'vue'
import type { VerbSetGroup, VerbGroup } from '../composables/usePermissions'
import VerbBadge from './VerbBadge.vue'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

const props = withDefaults(
  defineProps<{
    group: VerbSetGroup
    size?: 'sm' | 'md'
  }>(),
  {
    size: 'md',
  }
)

const borderColor = computed(() => {
  const colors: Record<VerbGroup, string> = {
    full: 'border-green-500/40',
    readWrite: 'border-blue-500/40',
    readDelete: 'border-orange-500/40',
    readOnly: 'border-border',
    writeOnly: 'border-yellow-500/40',
    custom: 'border-purple-500/40',
    none: 'border-destructive/40',
  }
  return colors[props.group.verbGroup]
})

const contentPadding = computed(() => {
  return props.size === 'sm'
    ? 'px-3 pb-2 pt-1'
    : 'px-4 pb-3 pt-1.5'
})

const legendPadding = computed(() => {
  return props.size === 'sm'
    ? 'ml-2 px-1.5'
    : 'ml-3 px-2'
})

const labelSize = computed(() => {
  return props.size === 'sm'
    ? 'text-[10px]'
    : 'text-xs'
})

const resourceChipSize = computed(() => {
  return props.size === 'sm'
    ? 'text-[11px] px-1.5 py-0.5'
    : 'text-xs px-2 py-0.5'
})
</script>

<template>
  <fieldset
    class="rounded-sm border bg-background max-w-lg"
    :class="borderColor"
  >
    <!-- Legend label on the border -->
    <legend
      :class="[labelSize, legendPadding, 'font-medium text-muted-foreground']"
    >
      {{ group.label }}
    </legend>

    <div :class="contentPadding">
      <!-- Verb badges -->
      <div class="flex flex-wrap gap-1 mb-3">
        <VerbBadge
          v-for="verb in group.verbs"
          :key="verb"
          :verb="verb"
        />
      </div>

      <!-- Resource chips -->
      <div class="flex flex-wrap gap-1.5">
        <template v-for="(res, idx) in group.resources" :key="`${res.apiGroup}/${res.resource}-${idx}`">
          <Tooltip v-if="res.resourceNames?.length">
            <TooltipTrigger as-child>
              <!-- Focusable: the names are nowhere else on the page. -->
              <span
                tabindex="0"
                class="inline-flex items-center gap-1 rounded-xs border border-border bg-muted/50 font-mono cursor-default"
                :class="resourceChipSize"
              >
                {{ res.resource }}
                <span v-if="res.apiGroup" class="text-muted-foreground">({{ res.apiGroup }})</span>
                <span class="text-muted-foreground">[{{ res.resourceNames.length }}]</span>
              </span>
            </TooltipTrigger>
            <TooltipContent side="bottom" class="max-w-xs">
              Restricted to: {{ res.resourceNames.join(', ') }}
            </TooltipContent>
          </Tooltip>

          <span
            v-else
            class="inline-flex items-center gap-1 rounded-xs border border-border bg-muted/50 font-mono"
            :class="resourceChipSize"
          >
            {{ res.resource }}
            <span v-if="res.apiGroup" class="text-muted-foreground">({{ res.apiGroup }})</span>
          </span>
        </template>
      </div>
    </div>
  </fieldset>
</template>
