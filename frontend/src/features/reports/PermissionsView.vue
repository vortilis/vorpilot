/**
 * PermissionsView - Visual report of current user's K8s permissions
 *
 * Shows permissions grouped by verb set (Full Access, Read Only, etc.)
 * with two view modes: Aggregated (all namespaces) and By Namespace.
 */
<script setup lang="ts">
import { ref, computed } from 'vue'
import { useRoute } from 'vue-router'
import { RefreshCw, Shield, ChevronDown, ChevronRight } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { usePermissions, type VerbSetGroup } from './composables/usePermissions'
import PermissionGroupCard from './components/PermissionGroupCard.vue'
import ReportPageHeader from './components/ReportPageHeader.vue'

const route = useRoute()
// Percent-encode per project convention — useGlobalKeyboard.ts and the
// redirects in router/index.ts both encode cluster names in URL paths. Cluster
// IDs may contain URI-reserved characters (e.g. arn:aws:eks:.../foo).
const clusterId = computed(() => encodeURIComponent(route.params.cluster as string))

const {
  loading,
  error,
  viewMode,
  refresh,
  aggregatedVerbSets,
  namespaceFingerprintGroups,
  stats,
} = usePermissions()

// Expanded namespaces in "By namespace" view
const expandedNamespaces = ref<Set<string>>(new Set())

function toggleNamespace(ns: string) {
  if (expandedNamespaces.value.has(ns)) {
    expandedNamespaces.value.delete(ns)
  } else {
    expandedNamespaces.value.add(ns)
  }
  // Force reactivity
  expandedNamespaces.value = new Set(expandedNamespaces.value)
}

function countResources(groups: VerbSetGroup[]): number {
  return groups.reduce((sum, g) => sum + g.resources.length, 0)
}
</script>

<template>
  <div class="relative h-full w-full">
    <div class="h-full flex flex-col bg-background">
    <!-- Header -->
    <ReportPageHeader
      title="Permissions"
      :fallback-route="() => `/c/${clusterId}`"
    >
      <template #icon>
        <Shield class="size-5 text-muted-foreground" />
      </template>
      <template #actions>
        <Button
          variant="ghost"
          size="sm"
          :disabled="loading"
          @click="refresh"
        >
          <RefreshCw class="size-4" :class="{ 'animate-spin': loading }" />
          <span class="ml-2">Refresh</span>
        </Button>
      </template>
    </ReportPageHeader>

    <!-- View mode toggle + stats -->
    <div class="px-4 py-2 border-b border-border">
      <div class="flex items-center justify-between">
        <div class="flex items-center gap-4 text-sm">
          <label class="flex items-center gap-2 cursor-pointer">
            <input
              type="radio"
              v-model="viewMode"
              value="aggregated"
              class="accent-[hsl(var(--primary))]"
            />
            <span>Aggregated (all namespaces)</span>
          </label>
          <label class="flex items-center gap-2 cursor-pointer">
            <input
              type="radio"
              v-model="viewMode"
              value="byNamespace"
              class="accent-[hsl(var(--primary))]"
            />
            <span>By namespace</span>
          </label>
        </div>

        <!-- Statistics -->
        <div v-if="stats" class="flex items-center gap-3 text-xs text-muted-foreground">
          <span>{{ stats.namespaceCount }} namespaces</span>
          <!-- Failed = namespace queries failed (network/permission) -->
          <span
            v-if="stats.hasFailures"
            class="text-status-warning"
            title="Some namespace queries failed (network or permission error)"
          >
            {{ stats.failedNamespaces }} failed
          </span>
          <!-- Incomplete = K8s RBAC too complex, only show if no failures (avoid redundancy) -->
          <span
            v-if="stats.isIncomplete && !stats.hasFailures"
            class="text-status-warning"
            title="Kubernetes couldn't compute all permission rules (complex RBAC)"
          >
            (incomplete)
          </span>
        </div>
      </div>
    </div>

    <!-- Content -->
    <div class="flex-1 overflow-auto p-4">
      <!-- Loading -->
      <div v-if="loading" class="flex items-center justify-center h-32">
        <RefreshCw class="size-6 animate-spin text-muted-foreground" />
      </div>

      <!-- Error -->
      <div v-else-if="error" class="text-destructive p-4 text-center">
        {{ error }}
      </div>

      <!-- Aggregated View -->
      <div v-else-if="viewMode === 'aggregated'">
        <div class="flex flex-wrap gap-3">
          <PermissionGroupCard
            v-for="group in aggregatedVerbSets"
            :key="group.verbs.join(',')"
            :group="group"
          />
        </div>

        <div v-if="aggregatedVerbSets.length === 0" class="text-muted-foreground text-center py-8">
          No permissions found
        </div>
      </div>

      <!-- By Namespace View -->
      <div v-else class="space-y-2">
        <!-- Namespace groups (by fingerprint) -->
        <div
          v-for="group in namespaceFingerprintGroups"
          :key="group.fingerprint"
          class="border border-border rounded-lg"
        >
          <button
            class="w-full text-left px-4 py-2 hover:bg-muted/50"
            @click="toggleNamespace(group.fingerprint)"
          >
            <div class="flex items-start justify-between gap-4">
              <div class="flex items-start gap-2 min-w-0">
                <component
                  :is="expandedNamespaces.has(group.fingerprint) ? ChevronDown : ChevronRight"
                  class="size-4 mt-0.5 shrink-0"
                />
                <div class="flex flex-wrap gap-1.5">
              <span
                v-for="ns in group.namespaces"
                :key="ns"
                class="inline-flex items-center rounded-xs border border-border bg-muted/50 px-2 py-0.5 text-xs font-mono"
              >
                {{ ns }}
              </span>
                </div>
              </div>
              <span class="text-sm text-muted-foreground shrink-0">
                {{ countResources(group.verbSets) }} resources
              </span>
            </div>
          </button>

          <!-- Permission cards (expanded) -->
          <div v-if="expandedNamespaces.has(group.fingerprint)" class="px-4 pb-4">
            <div class="flex flex-wrap gap-2">
              <PermissionGroupCard
                v-for="vs in group.verbSets"
                :key="vs.verbs.join(',')"
                :group="vs"
                size="sm"
              />
            </div>
          </div>
        </div>
      </div>
    </div>
    </div>
  </div>
</template>
