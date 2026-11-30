<template>
  <!--
    TemplateSidebar - Vertical list of YAML templates for createMode.
    Sections: MACROS (sorted by macro number) | OTHER (drag & drop order).
    Right edge: resize handle (BottomPanel.vue pattern, ew-resize).
  -->
  <div class="template-sidebar" :style="{ width: sidebarWidth + 'px' }">
    <!-- Sidebar header -->
    <div class="template-sidebar__header">
      <span class="text-xs font-medium text-muted-foreground uppercase tracking-wider">Templates</span>
      <!-- [+] New dropdown - always shows all 3 options (simplified, no conditional logic) -->
      <DropdownMenu>
        <DropdownMenuTrigger as-child>
          <Button variant="ghost" size="icon" class="size-5 shrink-0">
            <Plus class="size-3.5" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem @click="emit('handle-new')">
            <FilePlus class="size-4 mr-2" /> New
          </DropdownMenuItem>
          <DropdownMenuItem @click="emit('show-new-from-template-dialog')">
            <FilePlus class="size-4 mr-2" /> New from Template...
          </DropdownMenuItem>
          <DropdownMenuItem @click="emit('open-file-dialog')">
            <Upload class="size-4 mr-2" /> From File...
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>

    <!-- Scrollable list -->
    <div ref="listRef" class="template-sidebar__list">
      <!-- MACROS section (always shown when macroTemplates has items) -->
      <template v-if="macroTemplates.length > 0">
        <div class="template-sidebar__section-label">MACROS</div>
        <div v-for="tpl in macroTemplates" :key="tpl.shortName" class="template-sidebar__macro">
          <Tooltip>
            <TooltipTrigger as-child>
              <button
                :data-template="tpl.shortName"
                class="template-sidebar__row"
                :class="{
                  'template-sidebar__row--active': tpl.shortName === activeTemplateShortName,
                  'template-sidebar__row--default': tpl.isDefault,
                }"
                @click="emit('apply-template', tpl)"
              >
                <span class="template-sidebar__macro-num text-muted-foreground">
                  {{ altKey }}{{ tpl.macroNumber }}
                </span>
                <span class="template-sidebar__name truncate">{{ tpl.shortName }}</span>
                <span
                  v-if="tpl.isDefault && isDefaultTemplateModified"
                  class="template-sidebar__modified-dot"
                />
              </button>
            </TooltipTrigger>
            <TooltipContent v-if="tpl.description" side="right">
              {{ tpl.description }}
            </TooltipContent>
          </Tooltip>
          <!-- Built-in slot: which built-in Alt+1 deploys. Beside the row,
               not inside it: no button within a button. Free too. -->
          <div v-if="tpl.isDefault" class="template-sidebar__mode" role="group" aria-label="Alt+1 deploys">
            <button
              v-for="seg in MODE_SEGMENTS"
              :key="seg.mode"
              type="button"
              :data-mode="seg.mode"
              class="template-sidebar__mode-btn"
              :class="{ 'template-sidebar__mode-btn--active': builtinMode === seg.mode }"
              :aria-pressed="builtinMode === seg.mode"
              :aria-label="seg.label"
              :disabled="!canSetBuiltinMode"
              :title="canSetBuiltinMode ? seg.title : 'Waiting for session'"
              @click.stop="emit('set-builtin-mode', seg.mode)"
            >
              <component :is="seg.icon" class="size-3" />
            </button>
          </div>
        </div>
      </template>

      <!-- OTHER section (always shown when otherTemplates has items) -->
      <template v-if="otherTemplates.length > 0">
        <div class="template-sidebar__section-label">OTHER</div>
        <Tooltip v-for="(tpl, idx) in otherTemplates" :key="tpl.shortName">
          <TooltipTrigger as-child>
            <button
              draggable="true"
              :data-template="tpl.shortName"
              class="template-sidebar__row"
              :class="{
                'template-sidebar__row--active': tpl.shortName === activeTemplateShortName,
                'template-sidebar__row--drag-over': dragOverIndex === idx,
              }"
              @click="emit('apply-template', tpl)"
              @dragstart="onDragStart(idx, $event)"
              @dragover.prevent="onDragOver(idx)"
              @drop.prevent="onDrop(idx)"
              @dragend="onDragEnd()"
            >
              <span class="template-sidebar__name truncate">{{ tpl.shortName }}</span>
            </button>
          </TooltipTrigger>
          <TooltipContent v-if="tpl.description" side="right">
            {{ tpl.description }}
          </TooltipContent>
        </Tooltip>
      </template>

      <!-- Empty state (defensive: default template always in MACROS, so this condition can't trigger) -->
      <div
        v-if="macroTemplates.length === 0 && otherTemplates.length === 0"
        class="template-sidebar__empty"
      >
        <span class="text-xs text-muted-foreground">No templates yet</span>
      </div>
    </div>

    <!-- Resize handle (right edge) - BottomPanel pattern -->
    <div class="template-sidebar__resize-handle" @mousedown="onResizeStart" />
  </div>
</template>

<script setup lang="ts">
/**
 * TemplateSidebar - Vertical sidebar listing YAML templates.
 *
 * Sections:
 * - MACROS: templates with macroNumber, sorted ascending, non-draggable
 * - OTHER: templates without macroNumber, drag & drop reorderable
 *
 * Resize: right edge drag handle (BottomPanel.vue pattern)
 * Persistence: width via localStorage (vorp:template-sidebar-width)
 * Drag: native HTML5 Drag API (useColumnInteractions.ts pattern)
 *
 * Exposes scrollToTemplate() for programmatic scroll after template save.
 * TooltipProvider ancestor is required (provided at app root via SidebarProvider).
 *
 * Built-in slot: the MACROS row of the built-in template carries a
 * Node | Shell segment that picks which built-in Alt+1 deploys. It emits
 * set-builtin-mode (the parent stores the choice and opens the other built-in
 * when one is open); disabled while the identity is unknown, since the choice
 * is stored per person.
 */
import { ref, computed, onUnmounted } from 'vue'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
} from '@/components/ui/dropdown-menu'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { Plus, FilePlus, Upload, Bug, SquareTerminal } from 'lucide-vue-next'
import type { YamlTemplate, BuiltinMode } from '@/stores/yamlTemplatesStore'

const props = defineProps<{
  macroTemplates: YamlTemplate[]
  otherTemplates: YamlTemplate[]
  activeTemplateShortName: string | null
  isDefaultTemplateModified: boolean
  sidebarWidth: number
  altKey: string
  /** Built-in mode macro slot 1 follows. */
  builtinMode: BuiltinMode
  /** False while the identity is unknown: the choice cannot be stored yet. */
  canSetBuiltinMode: boolean
}>()

/** The two segments of the built-in slot. */
const MODE_SEGMENTS = [
  { mode: 'node', label: 'Node', icon: Bug, title: 'Node: privileged debug pod with host access and cluster-admin kubectl' },
  { mode: 'shell', label: 'Shell', icon: SquareTerminal, title: 'Shell: pod in the selected namespace, kubectl and network tools, no host access' },
] as const satisfies ReadonlyArray<{ mode: BuiltinMode; label: string; icon: unknown; title: string }>

const emit = defineEmits<{
  'set-builtin-mode': [mode: BuiltinMode]
  'apply-template': [tpl: YamlTemplate]
  'handle-new': []
  'show-new-from-template-dialog': []
  'open-file-dialog': []
  'resize': [width: number]
  'reorder': [fromIndex: number, toIndex: number]
}>()

// -- Template ref for scroll --------------------------------------------------

const listRef = ref<HTMLElement | null>(null)

/**
 * Scroll sidebar list to make a specific template visible.
 * Called from parent via sidebarRef.value?.scrollToTemplate(shortName).
 */
function scrollToTemplate(shortName: string): void {
  if (!listRef.value) return
  const row = listRef.value.querySelector(
    `[data-template="${CSS.escape(shortName)}"]`
  ) as HTMLElement | null
  row?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}

defineExpose({ scrollToTemplate })

// -- Resize (BottomPanel.vue pattern) -----------------------------------------

const isResizing = ref(false)
let resizeStartX = 0
let resizeStartWidth = 0

function onResizeStart(event: MouseEvent): void {
  event.preventDefault()
  isResizing.value = true
  resizeStartX = event.clientX
  resizeStartWidth = props.sidebarWidth
  document.addEventListener('mousemove', onResizeMove)
  document.addEventListener('mouseup', onResizeEnd)
  document.body.style.cursor = 'ew-resize'
  document.body.style.userSelect = 'none'
}

function onResizeMove(event: MouseEvent): void {
  if (!isResizing.value) return
  const delta = event.clientX - resizeStartX
  emit('resize', resizeStartWidth + delta)
}

function onResizeEnd(): void {
  isResizing.value = false
  document.removeEventListener('mousemove', onResizeMove)
  document.removeEventListener('mouseup', onResizeEnd)
  document.body.style.cursor = ''
  document.body.style.userSelect = ''
}

// -- Drag & Drop (useColumnInteractions.ts pattern) ---------------------------

const dragFromIndex = ref<number | null>(null)
const dragOverIndex = ref<number | null>(null)

function onDragStart(idx: number, event: DragEvent): void {
  dragFromIndex.value = idx
  event.dataTransfer!.effectAllowed = 'move'
  event.dataTransfer!.setData('text/plain', String(idx))
}

function onDragOver(idx: number): void {
  if (dragFromIndex.value === null || dragFromIndex.value === idx) return
  dragOverIndex.value = idx
}

function onDrop(toIndex: number): void {
  if (dragFromIndex.value === null) return
  emit('reorder', dragFromIndex.value, toIndex)
  onDragEnd()
}

function onDragEnd(): void {
  dragFromIndex.value = null
  dragOverIndex.value = null
}

// -- Memory cleanup -----------------------------------------------------------

onUnmounted(() => {
  document.removeEventListener('mousemove', onResizeMove)
  document.removeEventListener('mouseup', onResizeEnd)
})
</script>

<style scoped>
/*
 * NOTE: Raw CSS properties like `flex-shrink: 0` are used in <style scoped> blocks.
 * Tailwind v4 naming constraints (e.g. shrink-0 instead of flex-shrink-0) apply
 * only to utility classes in <template>, not to raw CSS properties.
 */
.template-sidebar {
  display: flex;
  flex-direction: column;
  flex-shrink: 0;
  border-right: 1px solid var(--border);
  background: var(--muted);
  position: relative;
  min-width: 120px;
  max-width: 280px;
}

.template-sidebar__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 0.375rem 0.5rem;
  border-bottom: 1px solid var(--border);
  flex-shrink: 0;
}

.template-sidebar__list {
  flex: 1;
  overflow-y: auto;
  padding: 0.25rem 0;
}

.template-sidebar__section-label {
  font-size: 0.65rem;
  font-weight: 600;
  letter-spacing: 0.06em;
  color: var(--muted-foreground);
  padding: 0.375rem 0.5rem 0.125rem;
  text-transform: uppercase;
}

.template-sidebar__row {
  display: flex;
  align-items: center;
  gap: 0.25rem;
  width: 100%;
  padding: 0.3125rem 0.5rem;
  font-size: 0.75rem;
  text-align: left;
  background: transparent;
  border: none;
  cursor: pointer;
  color: var(--foreground);
  border-left: 2px solid transparent;
  transition: background 0.1s, border-color 0.1s;
}

.template-sidebar__row:hover {
  background: color-mix(in oklch, var(--accent) 60%, transparent);
}

.template-sidebar__row--active {
  border-left-color: var(--primary);
  background: color-mix(in oklch, var(--primary) 10%, transparent);
}

.template-sidebar__row--default {
  border-left-style: dashed;
}

/* MACROS entry: the row, plus the mode segment on the built-in one */
.template-sidebar__macro {
  display: flex;
  align-items: center;
}

.template-sidebar__macro > .template-sidebar__row {
  flex: 1;
  min-width: 0;
}

.template-sidebar__mode {
  display: flex;
  gap: 1px;
  padding-right: 0.375rem;
  flex-shrink: 0;
}

.template-sidebar__mode-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.125rem;
  height: 1.125rem;
  border: none;
  border-radius: 3px;
  background: transparent;
  color: var(--muted-foreground);
  cursor: pointer;
  transition: background 0.1s, color 0.1s;
}

.template-sidebar__mode-btn:hover:not(:disabled) {
  background: color-mix(in oklch, var(--accent) 60%, transparent);
  color: var(--foreground);
}

.template-sidebar__mode-btn--active {
  background: color-mix(in oklch, var(--primary) 18%, transparent);
  color: var(--primary);
}

.template-sidebar__mode-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.template-sidebar__row--drag-over {
  background: color-mix(in oklch, var(--primary) 20%, transparent);
}

.template-sidebar__macro-num {
  font-size: 0.7rem;
  font-family: monospace;
  flex-shrink: 0;
  min-width: 1.5rem;
}

.template-sidebar__name {
  flex: 1;
  min-width: 0;
}

.template-sidebar__modified-dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--status-warning);
  flex-shrink: 0;
}

.template-sidebar__empty {
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 1rem 0.5rem;
}

.template-sidebar__resize-handle {
  position: absolute;
  top: 0;
  right: 0;
  width: 4px;
  height: 100%;
  cursor: ew-resize;
  background: transparent;
  transition: background 0.15s;
}

.template-sidebar__resize-handle:hover,
.template-sidebar__resize-handle:active {
  background: color-mix(in oklch, var(--primary) 30%, transparent);
}
</style>
