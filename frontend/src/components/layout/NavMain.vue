<script setup lang="ts">
/**
 * NavMain - Main navigation for cluster sections
 *
 * Based on shadcn sidebar-07 NavMain component
 * Uses collapsible groups with sub-items
 *
 * IMPORTANT: Uses router-link for SPA navigation (not <a href>)
 *
 * Star icons for Quick Access:
 * - Hover over item to see star
 * - Click star to add/remove from favorites
 * - Filled star = in favorites (always visible)
 *
 * Alias context menu:
 * - Right-click sub-item → DropdownMenu opens with alias input
 * - Enter saves, Escape closes
 * - Badge shows current alias inline (custom = primary, built-in = muted)
 *
 * Display alias logic: getDisplayAlias() is a local function here (not from aliasStore).
 * Only NavMain needs display alias currently — if more consumers appear, extract to store.
 */
import type { LucideIcon } from "lucide-vue-next"
import { ChevronRight } from "lucide-vue-next"
import { ref } from 'vue'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@/components/ui/collapsible"
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import NavResourceItem from "@/components/layout/NavResourceItem.vue"
import { useQuickAccessStore } from '@/stores/quickAccessStore'
import { useAliasStore } from '@/stores/aliasStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { getAliasesForResource } from '@/services/commandParser'

const quickAccessStore = useQuickAccessStore()
const aliasStore = useAliasStore()
const discoveryStore = useDiscoveryStore()

/** All nine slots taken — the star cannot add (removing still works). */
function isQuickAccessFull(name: string): boolean {
  if (!name) return false
  if (quickAccessStore.isFavorite(name)) return false
  return !quickAccessStore.canAddSlot()
}

// Alias menu state — tracks which sub-item has its menu open + edit input value
const aliasMenuOpen = ref<Record<string, boolean>>({})
const aliasInputValue = ref<Record<string, string>>({})

defineProps<{
  items: {
    title: string
    url: string
    icon?: LucideIcon
    categoryKey: string
    subGroups?: {
      groupName: string
      subGroupKey: string
      items: {
        title: string
        url: string
        apiPath?: string
        resourceName?: string
        resourceKey?: string
        versionBadge?: string
      }[]
    }[]
    items?: {
      title: string
      url: string
      /** API path for tooltip (e.g., "apps/v1/deployments") */
      apiPath?: string
      /** Resource name for display (e.g., "deployments") */
      resourceName?: string
      /** Resource key for routing (e.g., "apps.deployments") */
      resourceKey?: string
      /** API group badge for name collisions (e.g., "events.k8s.io") */
      apiGroup?: string
    }[]
  }[]
  /** Check if category should be open */
  isCategoryOpen: (categoryKey: string) => boolean
  /** Set category open/close state */
  setCategoryOpen: (categoryKey: string, open: boolean) => void
  /** Check if item is active (matches current route) */
  isItemActive: (resourceKey: string) => boolean
  /** Sub-group open/close state (for nested collapsibles) */
  isSubGroupOpen?: (subGroupKey: string) => boolean
  /** Set sub-group open/close state */
  setSubGroupOpen?: (subGroupKey: string, open: boolean) => void
}>()

/**
 * Toggle favorite status for a resource
 */
function toggleFavorite(name: string, key: string, gvr: string, event: MouseEvent): void {
  event.preventDefault()
  event.stopPropagation()

  if (quickAccessStore.isFavorite(name)) {
    quickAccessStore.removeByName(name)
  } else {
    quickAccessStore.add(name, key, gvr)
  }
}

// Open alias menu on right-click — prevent browser default context menu
function handleContextMenu(event: MouseEvent, resourceKey: string): void {
  event.preventDefault()
  event.stopPropagation()
  // Pre-fill input with existing custom alias or empty string
  const existing = getCustomAliasForResource(resourceKey)
  aliasInputValue.value[resourceKey] = existing ?? ''
  aliasMenuOpen.value[resourceKey] = true
}

// Get current custom alias display value for this resource key
function getCustomAliasForResource(resourceKey: string): string | undefined {
  return Object.entries(aliasStore.customAliases)
    .find(([, v]) => v === resourceKey)?.[0]
}

// Local function — only NavMain needs this; aliasStore provides data, not display logic
// Get display alias for badge (custom first, then discovery, then shortest built-in).
function getDisplayAlias(resourceName: string, resourceKey: string): string | undefined {
  const custom = getCustomAliasForResource(resourceKey)
  if (custom) return custom
  // Fallback: K8s API discovery short names
  const apiResource = discoveryStore.getResource(resourceName)
  if (apiResource?.shortNames?.length) return apiResource.shortNames[0]
  // Fallback: shortest built-in alias
  const builtIn = getAliasesForResource(resourceName)
  return builtIn[0]
}

// Check if resource has a custom alias (controls badge color + Remove button).
function isCustomAlias(resourceKey: string): boolean {
  return aliasStore.hasCustomAlias(resourceKey)
}

// Save alias from input field.
function saveAlias(resourceKey: string): void {
  const value = aliasInputValue.value[resourceKey]?.trim()
  if (!value) return
  aliasStore.setAlias(value, resourceKey)
  aliasMenuOpen.value[resourceKey] = false
}

// Remove custom alias for this resource.
function removeAlias(resourceKey: string): void {
  aliasStore.removeAliasForResource(resourceKey)
  aliasMenuOpen.value[resourceKey] = false
}

// Handle keyboard in alias input. Enter delegates to saveAlias which owns
// the gate decision (no duplicate guard here — keeps the toast path
// authoritative).
function handleAliasInputKeydown(event: KeyboardEvent, resourceKey: string): void {
  if (event.key === 'Enter') {
    event.preventDefault()
    saveAlias(resourceKey)
  } else if (event.key === 'Escape') {
    event.preventDefault()
    aliasMenuOpen.value[resourceKey] = false
  }
}
</script>

<template>
  <SidebarGroup>
    <SidebarGroupLabel>Platform</SidebarGroupLabel>
    <SidebarMenu>
      <Collapsible
        v-for="item in items"
        :key="item.title"
        as-child
        :open="isCategoryOpen(item.categoryKey)"
        class="group/collapsible"
        @update:open="(open: boolean) => setCategoryOpen(item.categoryKey, open)"
      >
        <SidebarMenuItem>
          <!-- Separator-style category header (matches the sub-group pattern, adds icon) -->
          <CollapsibleTrigger
            class="flex w-full items-center gap-1.5 px-2 py-1 cursor-pointer
                   text-[11px] font-medium uppercase tracking-wider
                   text-muted-foreground hover:text-muted-foreground
                   transition-colors group-data-[collapsible=icon]:hidden"
          >
            <component :is="item.icon" v-if="item.icon" class="size-3 shrink-0" />
            <span class="truncate">{{ item.title }}</span>
            <span class="ml-auto text-[10px] tabular-nums opacity-60 group-data-[collapsible=icon]:hidden">
              {{ item.subGroups?.length
                ? item.subGroups.reduce((n, sg) => n + sg.items.length, 0)
                : item.items?.length ?? 0 }}
            </span>
            <ChevronRight
              class="size-3 shrink-0 transition-transform duration-200
                     group-data-[state=open]/collapsible:rotate-90"
            />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <!-- Sub-grouped rendering (custom category with API groups) -->
            <template v-if="item.subGroups?.length">
              <ul class="flex min-w-0 flex-col gap-0.5 py-0.5
                         group-data-[collapsible=icon]:hidden">
                <Collapsible
                  v-for="sg in item.subGroups"
                  :key="sg.subGroupKey"
                  :open="isSubGroupOpen?.(sg.subGroupKey) ?? false"
                  class="group/subcollapsible"
                  @update:open="(open: boolean) => setSubGroupOpen?.(sg.subGroupKey, open)"
                >
                  <!-- Separator-style sub-group header -->
                  <CollapsibleTrigger
                    class="flex w-full items-center gap-1 px-2 py-1 cursor-pointer
                           text-[11px] font-medium uppercase tracking-wider
                           text-muted-foreground hover:text-muted-foreground
                           transition-colors"
                  >
                    <span class="truncate">{{ sg.groupName }}</span>
                    <span class="ml-auto text-[10px] tabular-nums opacity-60 group-data-[collapsible=icon]:hidden">
                      {{ sg.items.length }}
                    </span>
                    <ChevronRight
                      class="size-3 shrink-0 transition-transform duration-200
                             group-data-[state=open]/subcollapsible:rotate-90"
                    />
                  </CollapsibleTrigger>

                  <CollapsibleContent>
                    <NavResourceItem
                      v-for="subItem in sg.items"
                      :key="subItem.resourceKey ?? subItem.title"
                      :sub-item="subItem"
                      :is-active="isItemActive(subItem.resourceKey ?? '')"
                      :is-favorite="!!(subItem.resourceName && quickAccessStore.isFavorite(subItem.resourceName))"
                      :alias-menu-open="!!(subItem.resourceKey && aliasMenuOpen[subItem.resourceKey])"
                      :alias-input-value="subItem.resourceKey ? (aliasInputValue[subItem.resourceKey] ?? '') : ''"
                      :display-alias="subItem.resourceName && subItem.resourceKey
                        ? getDisplayAlias(subItem.resourceName, subItem.resourceKey)
                        : undefined"
                      :is-custom-alias="!!(subItem.resourceKey && isCustomAlias(subItem.resourceKey))"
                      :is-quick-access-full="!!(subItem.resourceName && isQuickAccessFull(subItem.resourceName))"
                      @contextmenu="subItem.resourceKey && handleContextMenu($event, subItem.resourceKey)"
                      @toggle-favorite="subItem.resourceName && subItem.resourceKey &&
                        toggleFavorite(subItem.resourceName, subItem.resourceKey, subItem.apiPath ?? '', $event)"
                      @save-alias="subItem.resourceKey && saveAlias(subItem.resourceKey)"
                      @remove-alias="subItem.resourceKey && removeAlias(subItem.resourceKey)"
                      @update:alias-menu-open="(v) => { if (subItem.resourceKey) aliasMenuOpen[subItem.resourceKey] = v }"
                      @update:alias-input-value="(v) => { if (subItem.resourceKey) aliasInputValue[subItem.resourceKey] = v }"
                      @alias-input-keydown="subItem.resourceKey && handleAliasInputKeydown($event, subItem.resourceKey)"
                    />
                  </CollapsibleContent>
                </Collapsible>
              </ul>
            </template>

            <!-- Flat rendering: styled <ul> replaces SidebarMenuSub (preserves <li> semantics + icon-mode hiding) -->
            <ul
              v-else
              class="flex min-w-0 flex-col gap-0.5 py-0.5
                     group-data-[collapsible=icon]:hidden"
            >
              <NavResourceItem
                v-for="subItem in item.items"
                :key="subItem.title"
                :sub-item="subItem"
                :is-active="isItemActive(subItem.resourceKey ?? '')"
                :is-favorite="!!(subItem.resourceName && quickAccessStore.isFavorite(subItem.resourceName))"
                :alias-menu-open="!!(subItem.resourceKey && aliasMenuOpen[subItem.resourceKey])"
                :alias-input-value="subItem.resourceKey ? (aliasInputValue[subItem.resourceKey] ?? '') : ''"
                :display-alias="subItem.resourceName && subItem.resourceKey
                  ? getDisplayAlias(subItem.resourceName, subItem.resourceKey)
                  : undefined"
                :is-custom-alias="!!(subItem.resourceKey && isCustomAlias(subItem.resourceKey))"
                :is-quick-access-full="!!(subItem.resourceName && isQuickAccessFull(subItem.resourceName))"
                @contextmenu="subItem.resourceKey && handleContextMenu($event, subItem.resourceKey)"
                @toggle-favorite="subItem.resourceName && subItem.resourceKey &&
                  toggleFavorite(subItem.resourceName, subItem.resourceKey, subItem.apiPath ?? '', $event)"
                @save-alias="subItem.resourceKey && saveAlias(subItem.resourceKey)"
                @remove-alias="subItem.resourceKey && removeAlias(subItem.resourceKey)"
                @update:alias-menu-open="(v) => { if (subItem.resourceKey) aliasMenuOpen[subItem.resourceKey] = v }"
                @update:alias-input-value="(v) => { if (subItem.resourceKey) aliasInputValue[subItem.resourceKey] = v }"
                @alias-input-keydown="subItem.resourceKey && handleAliasInputKeydown($event, subItem.resourceKey)"
              />
            </ul>
          </CollapsibleContent>
        </SidebarMenuItem>
      </Collapsible>
    </SidebarMenu>
  </SidebarGroup>
</template>
