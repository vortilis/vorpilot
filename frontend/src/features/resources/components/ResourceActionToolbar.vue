<script setup lang="ts">
/**
 * ResourceActionToolbar — a resource's actions as toolbar buttons, the same on
 * the resource table and on the detail page. Actions of one group (Logs and
 * Logs (Panel), …) are one split button showing the action chosen for the
 * whole app (toolbarGroups.ts, useToolbarGroupChoice); the others are buttons
 * of their own, in registry order. The root lays its buttons out in the host's
 * flex row (display: contents), so the host puts its own buttons beside them.
 */
import { computed } from 'vue'
import { formatHotkey, type HotkeyDefinition } from '@/composables/keyboard'
import { toolbarItems } from '../lib/toolbarGroups'
import { useToolbarGroupChoice } from '../composables/useToolbarGroupChoice'
import ActionSplitButton from './ActionSplitButton.vue'
import ToolbarButton from './ToolbarButton.vue'

const props = withDefaults(defineProps<{
  actions: HotkeyDefinition[]
  /** No target to act on (the table with nothing focused or selected). */
  disabled?: boolean
}>(), { disabled: false })

const emit = defineEmits<{
  run: [action: HotkeyDefinition]
}>()

const { chosen, choose } = useToolbarGroupChoice()
const items = computed(() => toolbarItems(props.actions, chosen.value))
</script>

<template>
  <div class="resource-action-toolbar">
    <template v-for="item in items" :key="item.kind === 'group' ? `group:${item.group}` : item.action.id">
      <ActionSplitButton
        v-if="item.kind === 'group'"
        :actions="item.actions"
        :active="item.active"
        :disabled="disabled"
        @run="action => emit('run', action)"
        @choose="id => choose(item.group, id)"
      />
      <ToolbarButton
        v-else
        :label="item.action.label"
        :hotkey="formatHotkey(item.action)"
        :disabled="disabled"
        :title="`${item.action.label} (${formatHotkey(item.action)})`"
        :data-testid="`toolbar-action-${item.action.id}`"
        @click="emit('run', item.action)"
      />
    </template>
  </div>
</template>

<style scoped>
.resource-action-toolbar {
  display: contents;
}
</style>
