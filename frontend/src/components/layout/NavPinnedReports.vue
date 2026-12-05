<!--
  NavPinnedReports - Compact shortcuts for pinned reports.

  Renders between SidebarContent and SidebarFooter (inserted by AppSidebar).
  Visible only when pinnedList.length > 0. Collapsed mode: icon + tooltip only
  (SidebarMenuButton handles collapsed mode automatically via tooltip prop).
  All shortcuts navigate via router; active route highlighted via :is-active
  on SidebarMenuButton. Pin icon on hover allows unpin directly from
  shortcuts area. Stale 'topology' ids carried over in localStorage from
  the old placeholder entry are filtered out below.

  The cluster reports open on the selected cluster and are hidden with none
  selected; Kubeconfig (Desktop only) has a path of its own and is shown
  regardless, so AppSidebar mounts this always and an empty list renders nothing.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { storeToRefs } from 'pinia'
import { Shield, Cable, Activity, Package, Pin, FileCog } from 'lucide-vue-next'
import { usePinnedReportsStore } from '@/stores/pinnedReportsStore'
import { useIdentity } from '@/composables/useIdentity'
import { buildReportPath, useContextStore } from '@/stores/contextStore'
import { useAppEdition } from '@/composables/useAppEdition'
import { isDesktopMode } from '@/composables/usePlatform'
import {
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  SidebarMenuAction,
} from '@/components/ui/sidebar'

type ReportItem = {
  id: string
  label: string
  icon: typeof Shield
  /** A page of its own, not the selected cluster's report */
  path?: string
}

const REPORT_ITEMS: ReportItem[] = [
  { id: 'permissions',    label: 'Permissions',    icon: Shield   },
  { id: 'port-forwards',  label: 'Port Forwards',  icon: Cable    },
  { id: 'helm-releases',  label: 'Helm Releases',  icon: Package  },
  { id: 'cluster-health', label: 'Cluster Health', icon: Activity },
  { id: 'kubeconfig',     label: 'Kubeconfig',     icon: FileCog, path: '/kubeconfig' },
]

const router = useRouter()
const route = useRoute()
const store = usePinnedReportsStore()
const identity = useIdentity()
const { portForwardAvailable } = useAppEdition()
const { cluster } = storeToRefs(useContextStore())

// A pinned report stays pinned but is not shown where it does not apply:
// Cluster Health for non-admins, Port Forwards on Server CE, Kubeconfig
// outside Desktop, a cluster report with no cluster selected.
const pinnedItems = computed<ReportItem[]>(() =>
  store.pinnedList
    .map(id => REPORT_ITEMS.find(r => r.id === id))
    .filter((r): r is ReportItem => r !== undefined)
    .filter(r => r.id !== 'cluster-health' || identity.value.isAdmin !== false)
    .filter(r => r.id !== 'port-forwards' || portForwardAvailable.value)
    .filter(r => r.id !== 'kubeconfig' || isDesktopMode())
    .filter(r => r.path !== undefined || !!cluster.value)
)

function onItemClick(item: ReportItem): void {
  const path = item.path ?? buildReportPath(item.id)
  if (path) router.push(path)
}
</script>

<template>
  <div
    v-if="pinnedItems.length > 0"
    class="border-t border-border px-2 py-1"
  >
    <SidebarMenu>
      <SidebarMenuItem
        v-for="item in pinnedItems"
        :key="item.id"
      >
        <SidebarMenuButton
          :tooltip="item.label"
          :is-active="route.name === item.id || (item.id === 'helm-releases' && route.name === 'helm-release')"
          @click="onItemClick(item)"
        >
          <component :is="item.icon" class="size-4" />
          <span>{{ item.label }}</span>
        </SidebarMenuButton>
        <!-- Unpin action: always show on hover for unpin -->
        <SidebarMenuAction
          :show-on-hover="true"
          class="text-muted-foreground"
          @click.stop="store.toggle(item.id)"
        >
          <Pin class="size-3.5" />
        </SidebarMenuAction>
      </SidebarMenuItem>
    </SidebarMenu>
  </div>
</template>
