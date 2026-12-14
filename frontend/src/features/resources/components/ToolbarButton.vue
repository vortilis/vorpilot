<script setup lang="ts">
/**
 * ToolbarButton — a button of the resource toolbars (the table's and the
 * detail page's): its label over its hotkey, an optional icon above them;
 * primary for the table's Deploy. ActionSplitButton draws the same frame split
 * in two. Native attributes — disabled, title, a click listener — fall through
 * to the button.
 */
import type { Component } from 'vue'

defineProps<{
  label: string
  hotkey?: string
  icon?: Component
  primary?: boolean
}>()
</script>

<template>
  <button type="button" class="action-btn" :class="{ 'action-btn--primary': primary }">
    <component :is="icon" v-if="icon" class="action-icon" />
    <span class="action-label">{{ label }}</span>
    <span v-if="hotkey" class="action-hotkey">{{ hotkey }}</span>
  </button>
</template>

<style scoped>
.action-btn {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-width: 56px;
  padding: 4px 8px;
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  transition: all 0.15s ease;
}

.action-btn:hover:not(:disabled) {
  background: var(--accent);
}

.action-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.action-label {
  font-size: 0.7rem;
  font-weight: 500;
  line-height: 1.2;
}

.action-hotkey {
  font-size: 0.6rem;
  color: var(--muted-foreground);
  opacity: 0.8;
  line-height: 1.2;
}

.action-icon {
  width: 14px;
  height: 14px;
}

.action-btn--primary {
  background: var(--primary);
  color: var(--primary-foreground);
  border-color: var(--primary);
}

.action-btn--primary:hover {
  background: var(--primary);
  opacity: 0.9;
}

.action-btn--primary .action-hotkey {
  color: var(--primary-foreground);
  opacity: 0.7;
}
</style>
