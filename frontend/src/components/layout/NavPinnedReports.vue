<!--
  NavPinnedReports - Compact shortcuts for pinned reports.

  Renders between SidebarContent and SidebarFooter (inserted by AppSidebar).
  Visible only when pinnedList.length > 0. Collapsed mode: icon + tooltip only
  (SidebarMenuButton handles collapsed mode automatically via tooltip prop).
  All shortcuts navigate via router; active route highlighted via :is-active
  on SidebarMenuButton. Pin icon on hover allows unpin directly from
  shortcuts area. Stale 'topology' ids carried over in localStorage from
  the old placeholder entry are filtered out below.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Shield, Cable, Activity, Package, Pin } from 'lucide-vue-next'
import { usePinnedReportsStore } from '@/stores/pinnedReportsStore'
import { useIdentity } from '@/composables/useIdentity'
import { buildReportPath } from '@/stores/contextStore'
import { useAppEdition } from '@/composables/useAppEdition'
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
}

const REPORT_ITEMS: ReportItem[] = [
  { id: 'permissions',    label: 'Permissions',    icon: Shield   },
  { id: 'port-forwards',  label: 'Port Forwards',  icon: Cable    },
  { id: 'helm-releases',  label: 'Helm Releases',  icon: Package  },
  { id: 'cluster-health', label: 'Cluster Health', icon: Activity },
]

const router = useRouter()
const route = useRoute()
const store = usePinnedReportsStore()
const identity = useIdentity()
const { portForwardAvailable } = useAppEdition()

// A pinned report stays pinned but is not shown where it does not apply:
// Cluster Health for non-admins, Port Forwards on Server CE.
const pinnedItems = computed<ReportItem[]>(() =>
  store.pinnedList
    .map(id => REPORT_ITEMS.find(r => r.id === id))
    .filter((r): r is ReportItem => r !== undefined)
    .filter(r => r.id !== 'cluster-health' || identity.value.isAdmin !== false)
    .filter(r => r.id !== 'port-forwards' || portForwardAvailable.value)
)

function onItemClick(item: ReportItem): void {
  const path = buildReportPath(item.id)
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
