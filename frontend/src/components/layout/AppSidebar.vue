/**
 * AppSidebar - Main application sidebar
 *
 * Structure:
 * - Header: ClusterSwitcher + NamespaceSelector + QuickAccess
 * - Content: Dynamic resource navigation from Discovery API
 * - Application: NavUser (auth editions) or NavCompact (non-auth editions), separated by border-t
 * - Footer: SidebarVersionFooter (edition + version, matches StatusBar style)
 *
 * Navigation is built dynamically from discoveryStore via useNavigation.
 * Shows skeleton while loading, hides on error.
 * Application button rendering is conditional on showsUser from useAppEdition
 * (NavUser where the edition source offers a user block, NavCompact otherwise).
 * Version footer hidden in collapsed (icon) sidebar mode.
 */
<script setup lang="ts">
import { computed, markRaw } from 'vue'
import type { SidebarProps } from "@/components/ui/sidebar"
import type { LucideIcon } from "lucide-vue-next"
import { storeToRefs } from 'pinia'

import {
  Box,
  Settings as SettingsIcon,
  Network,
  HardDrive,
  Server,
  Puzzle,
} from "lucide-vue-next"
import NavMain from "@/components/layout/NavMain.vue"
import NavReports from "@/components/layout/NavReports.vue"
import NavPinnedReports from "@/components/layout/NavPinnedReports.vue"
import NavUser from "@/components/layout/NavUser.vue"
import NavCompact from "@/components/layout/NavCompact.vue"
import ClusterSwitcher from "@/components/layout/ClusterSwitcher.vue"
import NamespaceSelector from "@/components/layout/NamespaceSelector.vue"
import QuickAccess from "@/components/layout/QuickAccess.vue"
import SidebarVersionFooter from "@/components/layout/SidebarVersionFooter.vue"
import { useContextStore } from "@/stores/contextStore"
import { useNavigation, type NavCategory, type NavSubGroup } from "@/composables/useNavigation"
import { useSidebarState } from '@/composables/useSidebarState'
import { useAppEdition } from "@/composables/useAppEdition"
import { useIdentity } from "@/composables/useIdentity"
import { Skeleton } from "@/components/ui/skeleton"

import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarRail,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarGroupContent,
} from "@/components/ui/sidebar"

const props = withDefaults(defineProps<SidebarProps>(), {
  collapsible: "icon",
})

const contextStore = useContextStore()
const { cluster } = storeToRefs(contextStore)
const { categories, isReady, isLoading } = useNavigation()
const { isCategoryOpen, setCategoryOpen, isItemActive, isSubGroupOpen, setSubGroupOpen } = useSidebarState(categories)

/** Check if cluster is selected */
const hasCluster = computed(() => !!cluster.value)

/** Map category icon names to Lucide components */
const iconMap: Record<string, LucideIcon> = {
  box: markRaw(Box),
  settings: markRaw(SettingsIcon),
  network: markRaw(Network),
  'hard-drive': markRaw(HardDrive),
  server: markRaw(Server),
  puzzle: markRaw(Puzzle),
}

/** Get icon component for category */
function getCategoryIcon(iconName: string): LucideIcon {
  return iconMap[iconName] ?? Box
}

/** Generate resource URL for current cluster, preserving namespace */
function resourceUrl(resource: string): string {
  if (!cluster.value) return '#'
  const base = `/c/${encodeURIComponent(cluster.value)}/${resource}`
  const ns = contextStore.namespace
  return ns ? `${base}?ns=${ns}` : base
}

/** Build API path for tooltip (e.g., "apps/v1/deployments" or "core/v1/pods") */
function buildApiPath(item: { group: string; version: string; name: string }): string {
  const groupPart = item.group || 'core'
  return `${groupPart}/${item.version}/${item.name}`
}

/** Convert NavCategory[] to NavMain format */
const navMainItems = computed(() => {
  return categories.value.map((cat: NavCategory) => ({
    title: cat.title,
    url: '#',
    icon: getCategoryIcon(cat.icon),
    categoryKey: cat.key,
    // Sub-groups (only for custom category, undefined for others)
    subGroups: cat.subGroups?.map((sg: NavSubGroup) => ({
      groupName: sg.groupName,
      subGroupKey: `${cat.key}:${sg.groupName}`,
      items: sg.items.map((item) => ({
        title: item.label,
        url: resourceUrl(item.key),
        apiPath: buildApiPath(item),
        resourceName: item.name,
        resourceKey: item.key,
        // NOTE: apiGroup intentionally omitted -- sub-group header shows API group name
        // Short badge: /{version}/{name}
        versionBadge: `/${item.version}/${item.name}`,
      })),
    })),
    items: cat.items.map((item) => ({
      title: item.label,
      url: resourceUrl(item.key),
      apiPath: buildApiPath(item),
      resourceName: item.name,
      resourceKey: item.key,
      apiGroup: item.apiGroup,
    })),
  }))
})

const { showsUser } = useAppEdition()

const identity = useIdentity()

/** User data for NavUser — the signed-in user, or a placeholder */
const userData = computed(() => {
  const email = identity.value.user || 'user@example.com'
  // Derive display name from email (part before @), capitalize first letter
  const name = email.includes('@')
    ? email.split('@')[0].replace(/^\w/, (c: string) => c.toUpperCase())
    : email
  return { name, email, avatar: '' }
})
</script>

<template>
  <Sidebar v-bind="props">
    <SidebarHeader>
      <ClusterSwitcher />
      <NamespaceSelector :disabled="!hasCluster" />
      <QuickAccess v-if="hasCluster" class="pb-2 border-b border-border" />
    </SidebarHeader>
    <SidebarContent>

      <!-- Loading skeleton -->
      <template v-if="isLoading && hasCluster">
        <SidebarGroup>
          <SidebarGroupLabel>Loading...</SidebarGroupLabel>
          <SidebarGroupContent class="px-2 space-y-2">
            <Skeleton class="h-8 w-full" />
            <Skeleton class="h-8 w-full" />
            <Skeleton class="h-8 w-full" />
          </SidebarGroupContent>
        </SidebarGroup>
      </template>

      <!-- Ready: show navigation -->
      <template v-else-if="isReady && hasCluster">
        <NavMain
          :items="navMainItems"
          :is-category-open="isCategoryOpen"
          :set-category-open="setCategoryOpen"
          :is-item-active="isItemActive"
          :is-sub-group-open="isSubGroupOpen"
          :set-sub-group-open="setSubGroupOpen"
        />
      </template>

      <!-- No cluster selected -->
      <template v-else-if="!hasCluster">
        <SidebarGroup>
          <SidebarGroupLabel class="text-muted-foreground">
            Select a cluster
          </SidebarGroupLabel>
        </SidebarGroup>
      </template>

      <!-- Error state: navigation hidden (ClusterSwitcher shows error) -->

      <!-- Reports: the cluster reports with the navigation, the Desktop's
           Kubeconfig always (NavReports hides what has no turn) -->
      <NavReports :cluster-reports="isReady && hasCluster" />
    </SidebarContent>
    <!-- Pinned report shortcuts, above footer; NavPinnedReports hides the ones
         that need a cluster when none is selected, itself when nothing is left -->
    <NavPinnedReports />
    <!-- Application button — separated from navigation -->
    <div class="border-t border-border p-2 group-data-[collapsible=icon]:border-t-0">
      <NavUser v-if="showsUser" :user="userData" />
      <NavCompact v-else />
    </div>
    <!-- Version footer — matches StatusBar style -->
    <SidebarFooter class="p-0">
      <SidebarVersionFooter />
    </SidebarFooter>
    <SidebarRail />
  </Sidebar>
</template>
