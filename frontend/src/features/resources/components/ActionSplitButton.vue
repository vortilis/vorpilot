<script setup lang="ts">
/**
 * ActionSplitButton — a toolbar group of actions (lib/toolbarGroups.ts) as one
 * button: the chosen action with its label and shortcut, and a chevron opening
 * the group's actions with a check at the chosen one. Choosing in the menu only
 * makes that action the button's (kept by useToolbarGroupChoice); it runs
 * nothing. Looks like the toolbar's other buttons (ToolbarButton).
 */
import { ChevronDown } from 'lucide-vue-next'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { formatHotkey, type HotkeyDefinition } from '@/composables/keyboard'

const props = defineProps<{
  actions: HotkeyDefinition[]
  active: HotkeyDefinition
  disabled: boolean
}>()

const emit = defineEmits<{
  run: [action: HotkeyDefinition]
  choose: [actionId: string]
}>()

function onChoose(id: unknown): void {
  if (typeof id === 'string' && id !== props.active.id) emit('choose', id)
}
</script>

<template>
  <div class="split" :class="{ 'split--disabled': disabled }" data-testid="action-split">
    <button
      class="split__main"
      :disabled="disabled"
      :title="`${active.label} (${formatHotkey(active)})`"
      data-testid="action-split-run"
      @click="emit('run', active)"
    >
      <span class="split__label">{{ active.label }}</span>
      <span class="split__hotkey">{{ formatHotkey(active) }}</span>
    </button>
    <DropdownMenu>
      <DropdownMenuTrigger as-child :disabled="disabled">
        <button class="split__toggle" :disabled="disabled" :aria-label="`Choose the ${active.label} button's action`" data-testid="action-split-menu">
          <ChevronDown class="size-3" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start">
        <DropdownMenuRadioGroup :model-value="active.id" @update:model-value="onChoose">
          <DropdownMenuRadioItem v-for="action in actions" :key="action.id" :value="action.id" :data-testid="`action-split-item-${action.id}`">
            <span class="grow">{{ action.label }}</span>
            <span class="ml-4 text-xs text-muted-foreground">{{ formatHotkey(action) }}</span>
          </DropdownMenuRadioItem>
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  </div>
</template>

<style scoped>
/* ToolbarButton's .action-btn, split in two halves sharing one frame. */
.split {
  display: flex;
  align-items: stretch;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: var(--muted);
  color: var(--foreground);
}
.split--disabled {
  opacity: 0.5;
}
.split__main,
.split__toggle {
  background: transparent;
  border: none;
  color: inherit;
  cursor: pointer;
  transition: all 0.15s ease;
}
.split__main {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-width: 56px;
  padding: 4px 8px;
  border-radius: 3px 0 0 3px;
}
.split__toggle {
  display: flex;
  align-items: center;
  padding: 0 4px;
  border-left: 1px solid var(--border);
  border-radius: 0 3px 3px 0;
}
.split__main:hover:not(:disabled),
.split__toggle:hover:not(:disabled) {
  background: var(--accent);
}
.split__main:disabled,
.split__toggle:disabled {
  cursor: not-allowed;
}
.split__label {
  font-size: 0.7rem;
  font-weight: 500;
  line-height: 1.2;
}
.split__hotkey {
  font-size: 0.6rem;
  color: var(--muted-foreground);
  opacity: 0.8;
  line-height: 1.2;
}
</style>
