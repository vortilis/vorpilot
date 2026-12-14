<!--
  ClusterHealthView - Cluster Health: the header and the tab bar; the tab
  itself is the child route below (clusterHealthTabs.ts), so each tab has its
  own link. Switching tabs replaces the history entry: Back leaves the report
  instead of stepping through tabs.

  Route: /c/:cluster/reports/cluster-health[/<tab>]
  meta: { isReport: true, hasBackNav: true }
-->
<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Activity } from 'lucide-vue-next'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import ReportPageHeader from './components/ReportPageHeader.vue'
import { CLUSTER_HEALTH_TABS, clusterHealthTabOf } from './clusterHealthTabs'

const route = useRoute()
const router = useRouter()
const clusterId = computed(() => route.params.cluster as string)

const activeTab = computed(() => clusterHealthTabOf(route)?.id ?? CLUSTER_HEALTH_TABS[0].id)

function selectTab(id: unknown) {
  const tab = CLUSTER_HEALTH_TABS.find((t) => t.id === id)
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
      `/c/:cluster` → `/c/:cluster/reports/cluster-health` — which is THIS
      view. Falling back to cluster root would create a no-op back button on
      direct-URL load for admins. Falling back to `/` escapes the cluster
      context entirely and matches "back exits the page."
    -->
    <ReportPageHeader
      title="Cluster Health"
      :subtitle="clusterId"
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
            v-for="tab in CLUSTER_HEALTH_TABS"
            :key="tab.id"
            :value="tab.id"
            class="text-xs"
            :data-testid="`cluster-health-tab-${tab.id}`"
          >
            {{ tab.title }}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent :value="activeTab" class="flex-1 min-h-0 mt-0" data-testid="cluster-health-tab-panel">
        <RouterView />
      </TabsContent>
    </Tabs>
  </div>
</template>
