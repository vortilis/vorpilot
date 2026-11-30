<script setup lang="ts">
/**
 * NavResourceItem - Shared sidebar resource item rendering
 *
 * Renders a single resource sub-item with:
 * - Star icon for Quick Access toggle
 * - Resource name (truncated)
 * - Version badge (sub-grouped items) or API group badge (flat items with collisions)
 * - Alias badge (custom or built-in)
 * - Tooltip with full name + API path
 * - Right-click context menu for alias editing
 *
 * Pure template component — all state management stays in NavMain.vue.
 */
import { Star, Layers } from "lucide-vue-next"
import { RouterLink } from 'vue-router'
import {
  SidebarMenuSubButton,
  SidebarMenuSubItem,
} from "@/components/ui/sidebar"
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip"
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { Button } from "@/components/ui/button"

defineProps<{
  /** Sub-item data (title, url, resourceKey, resourceName, apiPath, versionBadge, apiGroup) */
  subItem: {
    title: string
    url: string
    apiPath?: string
    resourceName?: string
    resourceKey?: string
    versionBadge?: string
    apiGroup?: string
  }
  /** Whether this item is the active route */
  isActive: boolean
  /** Whether this item is a favorite */
  isFavorite: boolean
  /** Alias menu open state for this item */
  aliasMenuOpen: boolean
  /** Alias input value for this item */
  aliasInputValue: string
  /** Display alias text (custom or built-in) */
  displayAlias?: string
  /** Whether alias is custom (affects badge color) */
  isCustomAlias: boolean
  /** All nine Quick Access slots are taken and this resource is not one of them. */
  isQuickAccessFull?: boolean
}>()

defineEmits<{
  contextmenu: [event: MouseEvent]
  toggleFavorite: [event: MouseEvent]
  saveAlias: []
  removeAlias: []
  'update:aliasMenuOpen': [value: boolean]
  'update:aliasInputValue': [value: string]
  aliasInputKeydown: [event: KeyboardEvent]
}>()
</script>

<template>
  <SidebarMenuSubItem class="group/subitem">
    <!-- With resourceKey: full context menu + tooltip -->
    <DropdownMenu
      v-if="subItem.resourceKey"
      :open="aliasMenuOpen"
      @update:open="(v) => { if (!v) $emit('update:aliasMenuOpen', false) }"
    >
      <DropdownMenuTrigger as-child>
        <Tooltip>
          <TooltipTrigger as-child>
            <SidebarMenuSubButton
              as-child
              :is-active="isActive"
              @contextmenu="$emit('contextmenu', $event)"
            >
              <RouterLink :to="subItem.url" class="flex items-center w-full min-w-0">
                <!-- Star icon for Quick Access -->
                <button
                  v-if="subItem.resourceName && subItem.resourceKey"
                  class="size-4 shrink-0 mr-1"
                  :class="isFavorite ? 'text-status-warning' : 'text-muted-foreground/30'"
                  :title="isQuickAccessFull ? 'All Quick Access slots are taken' : undefined"
                  @click="$emit('toggleFavorite', $event)"
                >
                  <Star
                    class="size-3"
                    :fill="isFavorite ? 'currentColor' : 'none'"
                  />
                </button>

                <span class="truncate min-w-0 shrink-0 grow">{{ subItem.title }}</span>

                <!-- Version badge (sub-grouped items, shrinks and hides before name truncates) -->
                <span
                  v-if="subItem.versionBadge"
                  class="ml-1 text-[10px] px-1 rounded-xs font-mono min-w-0 shrink truncate bg-muted text-muted-foreground"
                >
                  {{ subItem.versionBadge }}
                </span>

                <!-- API group badge (flat items with name collisions) -->
                <span
                  v-if="subItem.apiGroup"
                  class="ml-1 inline-flex items-center gap-0.5 text-[10px] px-1 rounded-xs font-mono shrink-0 border border-border text-muted-foreground"
                >
                  <Layers class="size-2.5" />
                  {{ subItem.apiGroup }}
                </span>

                <!-- Alias badge -->
                <span
                  v-if="displayAlias"
                  class="ml-1 text-[10px] px-1 rounded-xs font-mono shrink-0"
                  :class="isCustomAlias
                    ? 'bg-primary/15 text-primary'
                    : 'bg-muted text-muted-foreground'"
                >
                  {{ displayAlias }}
                </span>
              </RouterLink>
            </SidebarMenuSubButton>
          </TooltipTrigger>
          <TooltipContent side="right" :side-offset="8" class="flex flex-col gap-0.5">
            <span class="font-medium">{{ subItem.title }}</span>
            <span v-if="subItem.apiPath" class="text-xs text-muted-foreground font-mono">{{ subItem.apiPath }}</span>
          </TooltipContent>
        </Tooltip>
      </DropdownMenuTrigger>

      <!-- Alias editor menu content -->
      <DropdownMenuContent align="start" class="p-2 min-w-[200px]">
        <p class="text-xs text-muted-foreground mb-1.5 px-0.5">Short name</p>
        <div class="flex items-center gap-1">
          <Input
            :model-value="aliasInputValue"
            placeholder="e.g. cert"
            class="h-7 text-xs font-mono"
            maxlength="20"
            @update:model-value="$emit('update:aliasInputValue', $event as string)"
            @keydown="$emit('aliasInputKeydown', $event)"
          />
          <Button
            size="sm"
            class="h-7 px-2 text-xs shrink-0"
            @click="$emit('saveAlias')"
          >
            Save
          </Button>
        </div>
        <button
          v-if="isCustomAlias"
          class="mt-1.5 w-full text-left text-xs text-destructive hover:text-destructive/80 px-0.5 py-0.5"
          @click="$emit('removeAlias')"
        >
          Remove alias
        </button>
        <div v-if="subItem.resourceName && subItem.resourceKey" class="mt-1.5 pt-1.5 border-t border-border">
          <button
            class="w-full text-left text-xs hover:text-foreground px-0.5 py-0.5"
            :class="isQuickAccessFull ? 'text-muted-foreground/60' : 'text-muted-foreground'"
            :title="isQuickAccessFull ? 'All Quick Access slots are taken' : undefined"
            @click="$emit('toggleFavorite', $event); $emit('update:aliasMenuOpen', false)"
          >
            {{ isFavorite ? 'Remove from Quick Access' : 'Add to Quick Access' }}
          </button>
        </div>
      </DropdownMenuContent>
    </DropdownMenu>

    <!-- Without resourceKey: simple tooltip only -->
    <template v-else>
      <Tooltip>
        <TooltipTrigger as-child>
          <SidebarMenuSubButton as-child :is-active="isActive">
            <RouterLink :to="subItem.url" class="flex items-center w-full">
              <span>{{ subItem.title }}</span>
            </RouterLink>
          </SidebarMenuSubButton>
        </TooltipTrigger>
        <TooltipContent side="right" :side-offset="8" class="flex flex-col gap-0.5">
          <span class="font-medium">{{ subItem.title }}</span>
          <span v-if="subItem.apiPath" class="text-xs text-muted-foreground font-mono">{{ subItem.apiPath }}</span>
        </TooltipContent>
      </Tooltip>
    </template>
  </SidebarMenuSubItem>
</template>
