<!--
  ClusterDashboardView - Cluster Dashboard: the header and the tab bar; the
  tab itself is the child route below (clusterDashboardTabs.ts), so each tab
  has its own link. Switching tabs replaces the history entry: Back leaves the
  report instead of stepping through tabs.

  Route: /c/:cluster/reports/cluster-dashboard[/<tab>]
  meta: { isReport: true, hasBackNav: true }
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity } from 'lucide-vue-next'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useClusterDisplayName } from '@/lib/clusterDisplay'
import ReportPageHeader from './components/ReportPageHeader.vue'
import { CLUSTER_DASHBOARD_TABS, clusterDashboardTabOf } from './clusterDashboardTabs'

const route = useRoute()
const router = useRouter()
const clusterId = computed(() => route.params.cluster as string)
const clusterName = useClusterDisplayName()

const activeTab = computed(() => clusterDashboardTabOf(route)?.id ?? CLUSTER_DASHBOARD_TABS[0].id)

function selectTab(id: unknown) {
  const tab = CLUSTER_DASHBOARD_TABS.find((t) => t.id === id)
  if (!tab || tab.id === activeTab.value) return
  // A tab's query (the upgrade target) belongs to that tab: not carried over.
  void router.replace({ name: tab.routeName, params: { cluster: clusterId.value } })
}
</script>

<template>
  <div class="flex flex-col h-full overflow-hidden bg-background">
    <!--
      Fallback is `/` (home), NOT `/c/${clusterId}` like the other three reports.
      Reason: for admin users, the router redirect at index.ts resolves
      `/c/:cluster` → `/c/:cluster/reports/cluster-dashboard` — which is THIS
      view. Falling back to cluster root would create a no-op back button on
      direct-URL load for admins. Falling back to `/` escapes the cluster
      context entirely and matches "back exits the page."
    -->
    <ReportPageHeader
      title="Cluster Dashboard"
      :subtitle="clusterName(clusterId)"
      :fallback-route="() => '/'"
    >
      <template #icon>
        <Activity class="size-5 text-muted-foreground" />
      </template>
    </ReportPageHeader>

    <!-- The route's tab is the one panel: the triggers point at it (aria-controls). -->
    <Tabs :model-value="activeTab" class="flex-1 min-h-0 flex flex-col gap-0" @update:model-value="selectTab">
      <div class="px-4 pt-2 border-b border-border shrink-0">
        <TabsList class="h-8">
          <TabsTrigger
            v-for="tab in CLUSTER_DASHBOARD_TABS"
            :key="tab.id"
            :value="tab.id"
            class="text-xs"
            :data-testid="`cluster-dashboard-tab-${tab.id}`"
          >
            {{ tab.title }}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent :value="activeTab" class="flex-1 min-h-0 mt-0" data-testid="cluster-dashboard-tab-panel">
        <RouterView />
      </TabsContent>
    </Tabs>
  </div>
</template>
