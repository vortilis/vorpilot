<!--
  NavReports - the Reports section at the bottom of the sidebar.

  It sits between the scrolling navigation and the user block and does not
  scroll with the navigation: the reports stay in reach however long the
  resource list is, so none needs pinning. AppSidebar mounts it always; it
  renders nothing when no item is left to show.

  Items, in this order (lib/appScreens.ts gives titles and icons):
  - the cluster reports (CLUSTER_REPORTS): Cluster Dashboard (admins only),
    Permissions, Port Forwards (with its active sessions; not on Server CE,
    which has no port-forward), Helm Releases. They open on the selected
    cluster and are listed whenever one is selected — not waiting for its
    navigation, also when that failed: the reports are made for a cluster in
    trouble, and a section that shrank on every cluster switch would jump.
  - Clusters and Kubeconfig (Desktop only): pages of their own, listed with
    no cluster selected too, last so the list above them never moves them.

  The section collapses to its header; the choice is kept in localStorage
  (one key for everyone: it names no cluster). It does not open by itself
  when one of its reports opens — the dashboard is where a cluster opens, so
  that would undo the choice on most cluster switches — the header is marked
  instead while the open report is hidden in it. In the sidebar's icon mode
  the header is gone and the icons always show: there the section has no
  other way to be reached, and the icon-mode state must not overwrite the
  user's choice for the wide sidebar.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { storeToRefs } from 'pinia'
import { ChevronRight } from 'lucide-vue-next'
import { APP_SCREENS, CLUSTER_REPORTS, appScreenPath, type ClusterReportId } from '@/lib/appScreens'
import { CLUSTER_DASHBOARD_ROUTE_NAMES } from '@/features/reports/clusterDashboardTabs'
import { useContextStore, buildReportPath } from '@/stores/contextStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { usePortForwardStore } from '@/stores/portForwardStore'
import { useIdentity } from '@/composables/useIdentity'
import { useAppEdition } from '@/composables/useAppEdition'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  SidebarMenuBadge,
  useSidebar,
} from '@/components/ui/sidebar'

/** Set while the user keeps the section collapsed; absent means open. */
const REPORTS_COLLAPSED_KEY = 'vorp:sidebar:reportsCollapsed'

/** The screens this section lists. */
type ReportId = ClusterReportId | 'clusters' | 'kubeconfig'

interface ReportItem {
  id: ReportId
  /** Route names that light the item. */
  activeOn: readonly string[]
  /** Active port-forward sessions, on Port Forwards only. */
  badge?: number
}

const router = useRouter()
const route = useRoute()
const { cluster } = storeToRefs(useContextStore())
const portForwardStore = usePortForwardStore()
const identity = useIdentity()
const { portForwardAvailable } = useAppEdition()
const { state: sidebarState, isMobile } = useSidebar()

const ACTIVE_ON: Readonly<Record<ReportId, readonly string[]>> = {
  'cluster-dashboard': CLUSTER_DASHBOARD_ROUTE_NAMES,
  'permissions': ['permissions'],
  'port-forwards': ['port-forwards'],
  'helm-releases': ['helm-releases', 'helm-release'],
  'clusters': ['clusters', 'cluster-page'],
  'kubeconfig': ['kubeconfig'],
}

/** Whether a cluster report applies to this user and deployment. */
function clusterReportShown(id: ClusterReportId): boolean {
  if (id === 'cluster-dashboard') return identity.value.isAdmin !== false
  if (id === 'port-forwards') return portForwardAvailable.value
  return true
}

const items = computed<ReportItem[]>(() => {
  const list: ReportItem[] = []
  if (cluster.value) {
    for (const id of CLUSTER_REPORTS) {
      if (!clusterReportShown(id)) continue
      list.push({
        id,
        activeOn: ACTIVE_ON[id],
        badge: id === 'port-forwards' ? portForwardStore.activeSessionCount : undefined,
      })
    }
  }
  if (isDesktopMode()) {
    for (const id of ['clusters', 'kubeconfig'] as const) list.push({ id, activeOn: ACTIVE_ON[id] })
  }
  return list
})

function isActive(item: ReportItem): boolean {
  return item.activeOn.includes(route.name as string)
}

function open(item: ReportItem): void {
  void router.push(appScreenPath(item.id, report => buildReportPath(report)))
}

function readCollapsed(): boolean {
  try {
    return localStorage.getItem(REPORTS_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}

function writeCollapsed(value: boolean): void {
  try {
    if (value) localStorage.setItem(REPORTS_COLLAPSED_KEY, '1')
    else localStorage.removeItem(REPORTS_COLLAPSED_KEY)
  } catch (e) {
    console.error('[NavReports] Failed to save the collapsed state:', e)
  }
}

const collapsed = ref(readCollapsed())

/** The sidebar shows icons only (the mobile sheet always shows it whole). */
const iconMode = computed(() => sidebarState.value === 'collapsed' && !isMobile.value)

const sectionOpen = computed(() => iconMode.value || !collapsed.value)

function onOpenChange(next: boolean): void {
  // The header is hidden in icon mode; nothing there may change the choice.
  if (iconMode.value) return
  collapsed.value = !next
  writeCollapsed(collapsed.value)
}

/** The open report is one of the items the collapsed section hides. */
const activeHidden = computed(() => !sectionOpen.value && items.value.some(isActive))
</script>

<template>
  <Collapsible
    v-if="items.length > 0"
    :open="sectionOpen"
    class="group/reports shrink-0 border-t border-border"
    data-testid="nav-reports"
    @update:open="onOpenChange"
  >
    <SidebarGroup class="py-1">
      <!-- Classes go on the label, not the trigger: only the label's own
           class passes cn(), which drops its muted text colour and svg size
           for these; the trigger's would merely be appended and lose. -->
      <SidebarGroupLabel
        as-child
        :class="[
          'w-full cursor-pointer gap-1.5 hover:text-sidebar-foreground [&>svg]:size-3.5 group-data-[collapsible=icon]:hidden',
          activeHidden && 'text-sidebar-foreground',
        ]"
      >
        <CollapsibleTrigger data-testid="nav-reports-toggle">
          <span>Reports</span>
          <span
            v-if="activeHidden"
            class="size-1.5 rounded-full bg-primary"
            title="The open report is in this section"
            data-testid="nav-reports-active-marker"
          >
            <span class="sr-only">The open report is in this section</span>
          </span>
          <ChevronRight
            class="ml-auto transition-transform duration-200 group-data-[state=open]/reports:rotate-90"
          />
        </CollapsibleTrigger>
      </SidebarGroupLabel>
      <CollapsibleContent>
        <SidebarMenu>
          <SidebarMenuItem v-for="item in items" :key="item.id">
            <SidebarMenuButton
              :tooltip="APP_SCREENS[item.id].title"
              :is-active="isActive(item)"
              :data-testid="`nav-report-${item.id}`"
              @click="open(item)"
            >
              <component :is="APP_SCREENS[item.id].icon" class="size-4" />
              <span>{{ APP_SCREENS[item.id].title }}</span>
            </SidebarMenuButton>
            <SidebarMenuBadge v-if="item.badge">
              {{ item.badge > 99 ? '99+' : item.badge }}
            </SidebarMenuBadge>
          </SidebarMenuItem>
        </SidebarMenu>
      </CollapsibleContent>
    </SidebarGroup>
  </Collapsible>
</template>
