/**
 * HelpModal - Keyboard shortcuts help modal
 *
 * Auto-generated from hotkeyRegistry.
 * Displays shortcuts grouped by category.
 * Opens on F1 key.
 */
<script setup lang="ts">
import { computed, ref, useId, onUnmounted, watch } from 'vue'
import { storeToRefs } from 'pinia'
import { Keyboard, ChevronRight } from 'lucide-vue-next'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from '@/components/ui/dialog'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { useHelpModalStore } from '@/stores/helpModalStore'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useRouteContext } from '@/composables/useRouteContext'
import {
  hotkeyRegistry,
  getAllCategories,
  formatHotkey,
} from '@/composables/keyboard/hotkeyRegistry'
import type { HotkeyDefinition } from '@/composables/keyboard/types'

const helpModalStore = useHelpModalStore()
const { isOpen } = storeToRefs(helpModalStore)

// Get current resource from route (e.g., 'apps.deployments' → 'deployments')
const { resourceType: routeResourceType } = useRouteContext()
const currentResource = computed(() => {
  const rt = routeResourceType.value
  if (!rt) return null
  // Extract base name: 'apps.deployments' → 'deployments'
  const parts = rt.split('.')
  return parts[parts.length - 1]
})

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const dialogsStore = useActionDialogsStore()
const dialogId = `help-modal-${useId()}`

// Track in dialog stack when open changes
watch(isOpen, (open) => {
  if (open) {
    dialogsStore.pushDialog(dialogId)
  } else {
    dialogsStore.popDialog(dialogId)
  }
})

// Cleanup on unmount
onUnmounted(() => {
  dialogsStore.popDialog(dialogId)
})

// Setup keyboard handling (no confirm action - informational modal)
const { dialogRef } = useDialogKeyboard({
  open: isOpen,
  onCancel: () => helpModalStore.close(),
  onConfirm: () => {}, // No confirm action for help modal
  depth: computed(() => dialogsStore.getDialogDepth(dialogId)),
})

// Get categories in display order
const categories = computed(() => getAllCategories())

// Group hotkeys by category
const hotkeysByCategory = computed(() => {
  const result: Record<string, HotkeyDefinition[]> = {}

  for (const category of categories.value) {
    result[category] = hotkeyRegistry.filter((h) => h.category === category)
  }

  return result
})

// ─────────────────────────────────────────────────────────────────────────────
// Actions Sub-grouping by resourceTypes
// ─────────────────────────────────────────────────────────────────────────────

interface ActionGroup {
  label: string
  hotkeys: HotkeyDefinition[]
}

/** Resource display order */
const resourceOrder = [
  'pods',
  'deployments',
  'daemonsets',
  'statefulsets',
  'replicasets',
  'jobs',
  'cronjobs',
  'services',
  'nodes',
  'namespaces',
]

/** Display name for single resource */
const resourceLabels: Record<string, string> = {
  'pods': 'Pods',
  'deployments': 'Deployments',
  'daemonsets': 'DaemonSets',
  'statefulsets': 'StatefulSets',
  'replicasets': 'ReplicaSets',
  'jobs': 'Jobs',
  'cronjobs': 'CronJobs',
  'services': 'Services',
  'nodes': 'Nodes',
  'namespaces': 'Namespaces',
}

// State for "Other resources" collapsible
const otherResourcesOpen = ref(false)

/** Build all action groups by resource type */
const allActionGroups = computed(() => {
  const actionsHotkeys = hotkeysByCategory.value['Actions'] || []

  // Separate "all resources" hotkeys from resource-specific ones
  const allResourcesHotkeys: HotkeyDefinition[] = []
  const groups = new Map<string, HotkeyDefinition[]>()

  for (const hotkey of actionsHotkeys) {
    if (!hotkey.resourceTypes) {
      allResourcesHotkeys.push(hotkey)
    } else {
      for (const resource of hotkey.resourceTypes) {
        if (!groups.has(resource)) {
          groups.set(resource, [])
        }
        groups.get(resource)!.push(hotkey)
      }
    }
  }

  return { allResourcesHotkeys, groups }
})

/** Primary groups: All Resources + current resource (always visible) */
const primaryActionGroups = computed<ActionGroup[]>(() => {
  const { allResourcesHotkeys, groups } = allActionGroups.value
  const result: ActionGroup[] = []

  // Always show "All Resources"
  if (allResourcesHotkeys.length > 0) {
    result.push({
      label: 'All Resources',
      hotkeys: allResourcesHotkeys,
    })
  }

  // Show current resource group if we have one selected
  const current = currentResource.value
  if (current && groups.has(current)) {
    result.push({
      label: resourceLabels[current] || current,
      hotkeys: groups.get(current)!,
    })
  }

  return result
})

/** Other groups: collapsed by default (all except All and current) */
const otherActionGroups = computed<ActionGroup[]>(() => {
  const { groups } = allActionGroups.value
  const current = currentResource.value
  const result: ActionGroup[] = []

  for (const resource of resourceOrder) {
    // Skip current resource (it's in primary)
    if (resource === current) continue

    const hotkeys = groups.get(resource)
    if (hotkeys && hotkeys.length > 0) {
      result.push({
        label: resourceLabels[resource] || resource,
        hotkeys,
      })
    }
  }

  return result
})

/** Whether to show collapsed section (has other groups AND has current resource selected) */
const showCollapsedSection = computed(() => {
  return currentResource.value !== null && otherActionGroups.value.length > 0
})

// Handle dialog open state change
function handleOpenChange(open: boolean) {
  if (!open) {
    helpModalStore.close()
  }
}
</script>

<template>
  <Dialog :open="isOpen" @update:open="handleOpenChange">
    <DialogContent ref="dialogRef" class="max-w-2xl max-h-[80vh] overflow-hidden flex flex-col">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <Keyboard class="size-5" />
          Keyboard Shortcuts
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Press F1 to toggle this help panel
      </DialogDescription>

      <div class="flex-1 overflow-y-auto pr-2 -mr-2">
        <div class="space-y-6">
          <template v-for="category in categories" :key="category">
            <!-- Actions category: sub-grouped by resourceTypes -->
            <section v-if="category === 'Actions'" class="space-y-4">
              <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide sticky top-0 bg-background py-1 z-10">
                {{ category }}
              </h3>

              <!-- Primary groups (All + current resource) -->
              <div
                v-for="group in primaryActionGroups"
                :key="group.label"
                class="space-y-2"
              >
                <h4 class="text-[11px] font-medium text-muted-foreground/70 pl-1">
                  {{ group.label }}
                </h4>
                <div class="hotkey-grid">
                  <div
                    v-for="hotkey in group.hotkeys"
                    :key="hotkey.id"
                    class="hotkey-card"
                    :title="hotkey.description"
                  >
                    <kbd class="hotkey-key">
                      {{ formatHotkey(hotkey) }}
                    </kbd>
                    <span class="hotkey-label">{{ hotkey.label }}</span>
                  </div>
                </div>
              </div>

              <!-- Other resources (collapsed) -->
              <Collapsible
                v-if="showCollapsedSection"
                v-model:open="otherResourcesOpen"
                class="space-y-2"
              >
                <CollapsibleTrigger class="flex items-center gap-1.5 text-[11px] font-medium text-primary/80 hover:text-primary pl-1 cursor-pointer transition-colors">
                  <ChevronRight
                    class="size-3.5 transition-transform"
                    :class="{ 'rotate-90': otherResourcesOpen }"
                  />
                  Other Resources ({{ otherActionGroups.length }})
                </CollapsibleTrigger>
                <CollapsibleContent class="space-y-4 pt-2">
                  <div
                    v-for="group in otherActionGroups"
                    :key="group.label"
                    class="space-y-2"
                  >
                    <h4 class="text-[11px] font-medium text-muted-foreground/70 pl-1">
                      {{ group.label }}
                    </h4>
                    <div class="hotkey-grid">
                      <div
                        v-for="hotkey in group.hotkeys"
                        :key="hotkey.id"
                        class="hotkey-card"
                        :title="hotkey.description"
                      >
                        <kbd class="hotkey-key">
                          {{ formatHotkey(hotkey) }}
                        </kbd>
                        <span class="hotkey-label">{{ hotkey.label }}</span>
                      </div>
                    </div>
                  </div>
                </CollapsibleContent>
              </Collapsible>

              <!-- Show all groups when no resource selected -->
              <template v-if="!showCollapsedSection">
                <div
                  v-for="group in otherActionGroups"
                  :key="group.label"
                  class="space-y-2"
                >
                  <h4 class="text-[11px] font-medium text-muted-foreground/70 pl-1">
                    {{ group.label }}
                  </h4>
                  <div class="hotkey-grid">
                    <div
                      v-for="hotkey in group.hotkeys"
                      :key="hotkey.id"
                      class="hotkey-card"
                      :title="hotkey.description"
                    >
                      <kbd class="hotkey-key">
                        {{ formatHotkey(hotkey) }}
                      </kbd>
                      <span class="hotkey-label">{{ hotkey.label }}</span>
                    </div>
                  </div>
                </div>
              </template>
            </section>

            <!-- Other categories: flat grid -->
            <section v-else class="space-y-3">
              <h3 class="text-xs font-medium text-muted-foreground uppercase tracking-wide sticky top-0 bg-background py-1">
                {{ category }}
              </h3>

              <div class="hotkey-grid">
                <div
                  v-for="hotkey in hotkeysByCategory[category]"
                  :key="hotkey.id"
                  class="hotkey-card"
                  :title="hotkey.description"
                >
                  <kbd class="hotkey-key">
                    {{ formatHotkey(hotkey) }}
                  </kbd>
                  <span class="hotkey-label">{{ hotkey.label }}</span>
                </div>
              </div>
            </section>
          </template>
        </div>
      </div>

      <div class="pt-4 border-t border-border mt-4">
        <p class="text-xs text-muted-foreground text-center">
          Press <kbd class="px-1.5 py-0.5 bg-muted rounded text-[10px] mx-1">Esc</kbd> to close
        </p>
      </div>
    </DialogContent>
  </Dialog>
</template>

<style scoped>
.hotkey-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(120px, 1fr));
  gap: 8px;
}

.hotkey-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 10px 8px 8px;
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: 8px;
  cursor: default;
  transition: background-color 0.15s ease;
}

.hotkey-card:hover {
  background: var(--accent);
}

.hotkey-key {
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 32px;
  min-height: 28px;
  padding: 4px 8px;
  font-family: ui-monospace, monospace;
  font-size: 0.75rem;
  font-weight: 500;
  background: var(--background);
  border: 1px solid var(--border);
  border-radius: 6px;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.05);
  white-space: nowrap;
}

.hotkey-label {
  font-size: 0.6875rem;
  color: var(--muted-foreground);
  text-align: center;
  line-height: 1.2;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
