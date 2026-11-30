/**
 * NavReports - Reports section in sidebar
 *
 * Shows Reports group with Permissions, Port Forwards, Helm Releases and Cluster Health.
 * - Permissions: router navigation to permissions report
 * - Port Forwards: router navigation to PF sessions with active count badge
 *   (hidden on Server CE, which has no port-forward)
 * - Helm Releases: router navigation to the Helm releases report (every deployment)
 * - Cluster Health: router navigation to cluster health dashboard
 *
 * Topology is intentionally NOT listed here -- it lives on the resource
 * detail page (per-resource graph) and was previously a placeholder
 * dialog in this menu.
 *
 * Each item has a pin button (SidebarMenuAction) to add/remove it from the
 * pinned shortcuts area above the sidebar footer. Pinned items show the pin
 * icon always; unpinned show it on hover only. Port Forwards badge is shifted
 * left (!right-7) to avoid overlap with the pin icon.
 */
<script setup lang="ts">
import { computed } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Shield, Cable, Activity, Package, Pin } from 'lucide-vue-next'
import { useContextStore, buildReportPath } from '@/stores/contextStore'
import { usePortForwardStore } from '@/stores/portForwardStore'
import { usePinnedReportsStore } from '@/stores/pinnedReportsStore'
import { useIdentity } from '@/composables/useIdentity'
import { storeToRefs } from 'pinia'
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  SidebarMenuBadge,
  SidebarMenuAction,
} from '@/components/ui/sidebar'
import { useAppEdition } from '@/composables/useAppEdition'

const router = useRouter()
const route = useRoute()
const contextStore = useContextStore()
const portForwardStore = usePortForwardStore()
const pinnedReportsStore = usePinnedReportsStore()
const identity = useIdentity()
const { cluster } = storeToRefs(contextStore)

/** Check if cluster is selected */
const hasCluster = computed(() => !!cluster.value)

/** Check if permissions route is active */
const isPermissionsActive = computed(() => route.name === 'permissions')

/** Check if port-forwards route is active */
const isPortForwardsActive = computed(() => route.name === 'port-forwards')

/** Check if cluster-health route is active */
const isClusterHealthActive = computed(() => route.name === 'cluster-health')

/** Check if the Helm releases report or a release page is active */
const isHelmActive = computed(() => route.name === 'helm-releases' || route.name === 'helm-release')

/** Active PF session count for badge */
const pfBadgeCount = computed(() => portForwardStore.activeSessionCount)

function navigateToReport(reportPath: string) {
  const path = buildReportPath(reportPath)
  if (path) router.push(path)
}

function onPermissionsClick() {
  navigateToReport('permissions')
}

function onPortForwardsClick() {
  navigateToReport('port-forwards')
}

function onClusterHealthClick() {
  navigateToReport('cluster-health')
}

function onHelmClick() {
  navigateToReport('helm-releases')
}

// Port Forwards is not offered on Server CE; Cluster Health is admin-only.
const { portForwardAvailable } = useAppEdition()
</script>

<template>
  <SidebarGroup v-if="hasCluster">
    <SidebarGroupLabel>Reports</SidebarGroupLabel>
    <SidebarMenu>
      <SidebarMenuItem>
        <SidebarMenuButton
          :tooltip="'Permissions'"
          :is-active="isPermissionsActive"
          @click="onPermissionsClick"
        >
          <Shield class="size-4" />
          <span>Permissions</span>
        </SidebarMenuButton>
        <SidebarMenuAction
          :show-on-hover="!pinnedReportsStore.isPinned('permissions')"
          :class="pinnedReportsStore.isPinned('permissions') ? 'text-foreground' : 'text-muted-foreground'"
          @click.stop="pinnedReportsStore.toggle('permissions')"
        >
          <Pin class="size-3.5" />
        </SidebarMenuAction>
      </SidebarMenuItem>
      <SidebarMenuItem v-if="portForwardAvailable">
        <SidebarMenuButton
          :tooltip="'Port Forwards'"
          :is-active="isPortForwardsActive"
          @click="onPortForwardsClick"
        >
          <Cable class="size-4" />
          <span>Port Forwards</span>
          <!-- Badge shifted left to clear the pin icon (both default to absolute right-1) -->
          <SidebarMenuBadge v-if="pfBadgeCount > 0" class="!right-7">
            {{ pfBadgeCount > 99 ? '99+' : pfBadgeCount }}
          </SidebarMenuBadge>
        </SidebarMenuButton>
        <SidebarMenuAction
          :show-on-hover="!pinnedReportsStore.isPinned('port-forwards')"
          :class="pinnedReportsStore.isPinned('port-forwards') ? 'text-foreground' : 'text-muted-foreground'"
          @click.stop="pinnedReportsStore.toggle('port-forwards')"
        >
          <Pin class="size-3.5" />
        </SidebarMenuAction>
      </SidebarMenuItem>
      <SidebarMenuItem>
        <SidebarMenuButton
          :tooltip="'Helm Releases'"
          :is-active="isHelmActive"
          @click="onHelmClick"
        >
          <Package class="size-4" />
          <span>Helm Releases</span>
        </SidebarMenuButton>
        <SidebarMenuAction
          :show-on-hover="!pinnedReportsStore.isPinned('helm-releases')"
          :class="pinnedReportsStore.isPinned('helm-releases') ? 'text-foreground' : 'text-muted-foreground'"
          @click.stop="pinnedReportsStore.toggle('helm-releases')"
        >
          <Pin class="size-3.5" />
        </SidebarMenuAction>
      </SidebarMenuItem>
      <SidebarMenuItem v-if="identity.isAdmin !== false">
        <SidebarMenuButton
          :tooltip="'Cluster Health'"
          :is-active="isClusterHealthActive"
          @click="onClusterHealthClick"
        >
          <Activity class="size-4" />
          <span>Cluster Health</span>
        </SidebarMenuButton>
        <SidebarMenuAction
          :show-on-hover="!pinnedReportsStore.isPinned('cluster-health')"
          :class="pinnedReportsStore.isPinned('cluster-health') ? 'text-foreground' : 'text-muted-foreground'"
          @click.stop="pinnedReportsStore.toggle('cluster-health')"
        >
          <Pin class="size-3.5" />
        </SidebarMenuAction>
      </SidebarMenuItem>
    </SidebarMenu>
  </SidebarGroup>
</template>
