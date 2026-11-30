<script setup lang="ts">
/**
 * QuickAccess - Favorite resources panel
 *
 * Shows favorited resource types with hotkey numbers.
 * - Click or press number to navigate
 * - X button to remove from favorites
 * - Drag handle to reorder items
 * - Inactive state for resources not in current cluster
 * - Collapsed mode: shows only number buttons
 */
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { useRouter } from 'vue-router'
import { VueDraggable } from 'vue-draggable-plus'
import { X, AlertCircle, GripVertical, List, LayoutGrid, CircleDot, EyeOff } from 'lucide-vue-next'
import { useQuickAccessStore, type QuickAccessItem } from '@/stores/quickAccessStore'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { resolveShortName } from '@/utils/resourceShortName'

import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarGroupContent,
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  useSidebar,
} from '@/components/ui/sidebar'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

const router = useRouter()
const quickAccessStore = useQuickAccessStore()
const contextStore = useContextStore()
const discoveryStore = useDiscoveryStore()
const { state, isMobile } = useSidebar()

const { sortedFavorites, displayMode } = storeToRefs(quickAccessStore)
const { cluster, namespace } = storeToRefs(contextStore)

// Collapsed state
const isCollapsed = computed(() => state.value === 'collapsed' && !isMobile.value)

// Local copy for VueDraggable (it needs mutable array).
const localFavorites = computed({
  get: () => [...sortedFavorites.value],
  set: (newItems: QuickAccessItem[]) => {
    // Reassign slot numbers based on new order
    const reordered = newItems.map((item, index) => ({
      ...item,
      slot: index + 1,
    }))
    quickAccessStore.reorder(reordered)
  },
})

// Check if resource exists in current cluster
function isAvailable(name: string): boolean {
  if (!discoveryStore.isReady) return true // Assume available while loading
  return !!discoveryStore.getResource(name)
}

// Navigate to resource (resolves to full key for consistent routing)
function navigateTo(item: QuickAccessItem): void {
  if (!cluster.value) return
  if (!isAvailable(item.name)) return

  // Resolve to full key (e.g., 'deployments' → 'apps.deployments')
  const fullKey = discoveryStore.resolveResourceKey(item.name) ?? item.key ?? item.name
  const isNamespaced = discoveryStore.isNamespaced(item.name)
  let path = `/c/${encodeURIComponent(cluster.value)}/${fullKey}`
  if (isNamespaced && namespace.value) {
    path += `?ns=${namespace.value}`
  }
  router.push(path)
}

// Remove from favorites
function removeFromFavorites(slot: number, event: MouseEvent): void {
  event.stopPropagation()
  quickAccessStore.remove(slot)
}

const isVisible = computed(() => sortedFavorites.value.length > 0)

/** Icon for current display mode toggle button */
const displayModeIcon = computed(() => {
  switch (displayMode.value) {
    case 'full': return List
    case 'grid': return LayoutGrid
    case 'badges': return CircleDot
    case 'hidden': return EyeOff
    default: return List
  }
})

/** Tooltip text for mode toggle */
const displayModeTooltip = computed(() => {
  switch (displayMode.value) {
    case 'full': return 'Switch to grid view'
    case 'grid': return 'Switch to badges view'
    case 'badges': return 'Hide panel'
    case 'hidden': return 'Switch to list view'
    default: return 'Switch view'
  }
})
</script>

<template>
  <SidebarGroup v-if="isVisible" class="py-0">
    <SidebarGroupLabel class="text-xs">
      Quick Access
      <Tooltip v-if="!isCollapsed">
        <TooltipTrigger as-child>
          <button
            class="ml-auto size-5 flex items-center justify-center rounded-xs text-muted-foreground hover:text-foreground transition-colors"
            @click.stop="quickAccessStore.cycleDisplayMode()"
          >
            <component :is="displayModeIcon" class="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent side="right" :side-offset="4">
          {{ displayModeTooltip }}
        </TooltipContent>
      </Tooltip>
    </SidebarGroupLabel>
    <SidebarGroupContent v-if="displayMode !== 'hidden' || isCollapsed">
      <!-- Collapsed mode: compact number buttons with tooltips -->
      <SidebarMenu v-if="isCollapsed">
        <SidebarMenuItem
          v-for="item in localFavorites"
          :key="item.slot"
        >
          <SidebarMenuButton
            :tooltip="item.name"
            :class="[
              !isAvailable(item.name) && 'opacity-50 cursor-not-allowed',
            ]"
            @click="navigateTo(item)"
          >
            <span
              class="flex items-center justify-center w-5 h-5 rounded-sm bg-sidebar-accent text-sidebar-accent-foreground font-mono font-bold text-xs"
            >
              {{ item.slot }}
            </span>
          </SidebarMenuButton>
        </SidebarMenuItem>
      </SidebarMenu>

      <!-- Expanded mode: Full (draggable list) -->
      <VueDraggable
        v-else-if="displayMode === 'full'"
        v-model="localFavorites"
        tag="ul"
        class="flex flex-col gap-0.5"
        handle=".drag-handle"
        ghost-class="opacity-50"
        :animation="150"
      >
        <SidebarMenuItem
          v-for="item in localFavorites"
          :key="item.slot"
          class="group/item"
        >
          <Tooltip>
            <TooltipTrigger as-child>
              <SidebarMenuButton
                :class="[
                  'relative',
                  !isAvailable(item.name) && 'opacity-50 cursor-not-allowed',
                ]"
                @click="navigateTo(item)"
              >
                <!-- Drag handle -->
                <div
                  class="drag-handle cursor-grab text-muted-foreground/40 hover:text-muted-foreground shrink-0 -ml-0.5 py-1"
                >
                  <GripVertical class="size-4" />
                </div>

                <!-- Slot number badge -->
                <span
                  class="w-5 h-5 flex items-center justify-center rounded-sm bg-sidebar-accent text-sidebar-accent-foreground font-mono font-bold text-xs"
                >
                  {{ item.slot }}
                </span>

                <!-- Resource name -->
                <span class="capitalize">{{ item.name }}</span>

                <!-- Unavailable indicator -->
                <AlertCircle
                  v-if="!isAvailable(item.name)"
                  class="ml-auto size-3.5 text-muted-foreground"
                />

                <!-- Remove button (on hover) -->
                <button
                  v-else
                  class="ml-auto size-4 opacity-0 group-hover/item:opacity-100 hover:text-destructive transition-opacity"
                  @click="removeFromFavorites(item.slot, $event)"
                >
                  <X class="size-3.5" />
                </button>
              </SidebarMenuButton>
            </TooltipTrigger>
            <TooltipContent side="right" :side-offset="8">
              <template v-if="isAvailable(item.name)">
                <span class="font-mono text-xs">{{ item.gvr }}</span>
              </template>
              <template v-else>
                <span class="text-muted-foreground"
                  >Not available in this cluster</span
                >
              </template>
            </TooltipContent>
          </Tooltip>
        </SidebarMenuItem>
      </VueDraggable>

      <!-- Expanded mode: Grid (3x3 compact) -->
      <ul v-else-if="displayMode === 'grid'" class="grid grid-cols-3 gap-1 px-2 py-1">
        <li
          v-for="item in localFavorites"
          :key="item.slot"
        >
          <Tooltip>
            <TooltipTrigger as-child>
              <button
                :class="[
                  'w-full flex items-center gap-1 py-1 px-1 rounded-xs',
                  'text-xs hover:bg-sidebar-accent transition-colors',
                  !isAvailable(item.name)
                    ? 'opacity-50 cursor-not-allowed'
                    : 'cursor-pointer',
                ]"
                @click="navigateTo(item)"
              >
                <span class="font-mono font-bold text-sidebar-accent-foreground text-[10px] leading-none">
                  {{ item.slot }}
                </span>
                <span class="text-muted-foreground truncate leading-none">
                  {{ resolveShortName(item.name, item.key) }}
                </span>
              </button>
            </TooltipTrigger>
            <TooltipContent side="right" :side-offset="4">
              <span class="capitalize">{{ item.name }}</span>
              <span v-if="!isAvailable(item.name)" class="text-muted-foreground ml-1">(unavailable)</span>
            </TooltipContent>
          </Tooltip>
        </li>
      </ul>

      <!-- Expanded mode: Badges (single row) -->
      <ul v-else class="flex flex-wrap gap-1 px-2 py-1">
        <li
          v-for="item in localFavorites"
          :key="item.slot"
        >
          <Tooltip>
            <TooltipTrigger as-child>
              <button
                :class="[
                  'size-6 flex items-center justify-center rounded-full',
                  'font-mono font-bold text-xs',
                  'bg-sidebar-accent text-sidebar-accent-foreground',
                  'hover:ring-1 hover:ring-ring transition-all',
                  !isAvailable(item.name)
                    ? 'opacity-50 cursor-not-allowed'
                    : 'cursor-pointer',
                ]"
                @click="navigateTo(item)"
              >
                {{ item.slot }}
              </button>
            </TooltipTrigger>
            <TooltipContent side="bottom" :side-offset="4">
              <span class="capitalize">{{ item.name }}</span>
              <span v-if="!isAvailable(item.name)" class="text-muted-foreground ml-1">(unavailable)</span>
            </TooltipContent>
          </Tooltip>
        </li>
      </ul>
    </SidebarGroupContent>
  </SidebarGroup>
</template>
