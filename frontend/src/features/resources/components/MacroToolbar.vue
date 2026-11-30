<script setup lang="ts">
/**
 * MacroToolbar.vue — Macro buttons for quick template deployment.
 *
 * Layout:
 * - built-in button (always visible, macro 1): debugPod (Node) or shellPod
 *   (Shell), following the built-in mode set in the Deploy view
 * - 4x2 grid for macros 2-9 (visible only if at least one assigned)
 *
 * Empty slots show "empty" label and are disabled.
 */
import { Bug, SquareTerminal, Trash2 } from 'lucide-vue-next'
import { useMacroToolbar } from '../composables/useMacroToolbar'
import { MACRO_NUMBERS } from '@/stores/yamlTemplatesStore'
import type { ResourceRow } from '@/services/adapters/types'

const props = defineProps<{
  clusterId: string
  resourceType?: string
  getFocusedItem?: () => ResourceRow | undefined
}>()

const {
  executeMacro,
  undeployMacro,
  hasMacrosAssigned,
  getMacroInfo,
  getMacroLabel,
  builtinMode,
  canExecute,
  altKey,
  ctrlAltKey,
} = useMacroToolbar({
  clusterId: () => props.clusterId,
  resourceType: () => props.resourceType ?? '',
  getFocusedItem: props.getFocusedItem,
})
</script>

<template>
  <div class="macro-toolbar">
    <!-- Built-in slot (always visible): Node or Shell by the built-in mode -->
    <button
      class="macro-btn"
      :disabled="!canExecute"
      :title="getMacroInfo(1).description ?? 'Deploy debug pod'"
      @click="executeMacro(1)"
    >
      <SquareTerminal v-if="builtinMode === 'shell'" class="macro-icon" />
      <Bug v-else class="macro-icon" />
      <span class="macro-label">{{ getMacroLabel(1) }}</span>
      <span class="macro-hotkey">{{ altKey }}1</span>
      <span
        class="macro-undeploy"
        :title="`Undeploy debug/shell pod (${ctrlAltKey}1)`"
        @click.stop="undeployMacro(1)"
      >
        <Trash2 class="macro-undeploy-icon" />{{ ctrlAltKey }}1
      </span>
    </button>

    <!-- 4x2 grid (only if hasMacrosAssigned) -->
    <div v-if="hasMacrosAssigned" class="macro-grid">
      <button
        v-for="num in MACRO_NUMBERS"
        :key="num"
        class="macro-btn"
        :class="{ 'macro-btn--empty': !getMacroInfo(num).assigned }"
        :disabled="!getMacroInfo(num).assigned || !canExecute"
        :title="getMacroInfo(num).description ?? (getMacroInfo(num).assigned ? getMacroLabel(num) : 'Not assigned')"
        @click="executeMacro(num)"
      >
        <span class="macro-label">{{ getMacroLabel(num) }}</span>
        <span class="macro-hotkey">{{ altKey }}{{ num }}</span>
        <span
          v-if="getMacroInfo(num).assigned"
          class="macro-undeploy"
          :title="`Undeploy macro ${num} (${ctrlAltKey}${num})`"
          @click.stop="undeployMacro(num)"
        >
          <Trash2 class="macro-undeploy-icon" />{{ ctrlAltKey }}{{ num }}
        </span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.macro-toolbar {
  display: flex;
  align-items: stretch;
  gap: 4px;
}

.macro-grid {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  grid-template-rows: repeat(2, 1fr);
  gap: 2px;
}

.macro-btn {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  /* Icon above the label: SquareTerminal fills its box, unlike Bug, and needs the room */
  gap: 4px;
  min-width: 56px;
  padding: 4px 6px;
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  transition: all 0.15s ease;
}

.macro-btn:hover:not(:disabled) {
  background: var(--accent);
}

.macro-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.macro-label {
  font-size: 0.65rem;
  font-weight: 500;
  line-height: 1.2;
}

.macro-icon {
  width: 12px;
  height: 12px;
}

/* Empty slot */
.macro-btn--empty {
  opacity: 0.4;
}

.macro-btn--empty:hover {
  background: repeating-linear-gradient(
    45deg,
    var(--muted),
    var(--muted) 4px,
    var(--muted-foreground) 4px,
    var(--muted-foreground) 5px
  );
  opacity: 0.3;
}

/* Hover badge for keyboard shortcut */
.macro-hotkey {
  position: absolute;
  top: -6px;
  right: -6px;
  padding: 1px 4px;
  font-size: 0.55rem;
  font-weight: 500;
  line-height: 1;
  background: var(--accent);
  border: 1px solid var(--border);
  border-radius: 999px;
  color: var(--foreground);
  opacity: 0;
  transition: opacity 0.15s ease;
  pointer-events: none;
}

.macro-btn:hover:not(:disabled) .macro-hotkey {
  opacity: 0.9;
}

/* Hide hotkey on empty slots */
.macro-btn--empty .macro-hotkey {
  display: none;
}

/* Undeploy badge — opposite corner from the deploy hotkey, clickable on hover */
.macro-undeploy {
  position: absolute;
  top: -6px;
  left: -6px;
  display: flex;
  align-items: center;
  gap: 1px;
  padding: 1px 4px;
  font-size: 0.55rem;
  font-weight: 500;
  line-height: 1;
  background: var(--accent);
  border: 1px solid var(--border);
  border-radius: 999px;
  color: var(--foreground);
  opacity: 0;
  /* Not clickable while hidden — only accepts clicks once revealed on hover. */
  pointer-events: none;
  cursor: pointer;
  transition:
    opacity 0.15s ease,
    background 0.15s ease,
    color 0.15s ease;
}

.macro-btn:hover:not(:disabled) .macro-undeploy {
  opacity: 0.9;
  pointer-events: auto;
}

.macro-undeploy:hover {
  opacity: 1;
  background: var(--destructive);
  /* white reads on the red destructive bg across all four themes (matches the
     project's `bg-destructive` + `text-white` convention) */
  color: white;
}

.macro-undeploy-icon {
  width: 10px;
  height: 10px;
}
</style>
