/**
 * PermissionsView - Visual report of current user's K8s permissions
 *
 * First what cluster-wide bindings grant, with the namespaces that have nothing
 * beyond it in one line; then the other namespaces, those with equal
 * permissions together. In each, resources grouped by verb set (Full Access,
 * Read Only, etc.). A namespace is never shown as having permissions that hold
 * only in another one.
 */
<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { useRoute } from 'vue-router'
import { RefreshCw, Shield, ChevronDown, ChevronRight } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { usePermissions, type VerbSetGroup } from './composables/usePermissions'
import NamespaceChips from './components/NamespaceChips.vue'
import PermissionGroupCard from './components/PermissionGroupCard.vue'
import ReportPageHeader from './components/ReportPageHeader.vue'

const route = useRoute()
// Percent-encode per project convention — useGlobalKeyboard.ts and the
// redirects in router/index.ts both encode cluster names in URL paths. Cluster
// IDs may contain URI-reserved characters (e.g. arn:aws:eks:.../foo).
const clusterId = computed(() => encodeURIComponent(route.params.cluster as string))

const { loading, error, report, refresh, checkingRest, restError, checkRest } = usePermissions()

const expandedGroups = ref<Set<string>>(new Set())
watch(() => route.params.cluster, () => { expandedGroups.value = new Set() })

function toggleGroup(fingerprint: string) {
  const next = new Set(expandedGroups.value)
  if (!next.delete(fingerprint)) next.add(fingerprint)
  expandedGroups.value = next
}

function countResources(groups: VerbSetGroup[]): number {
  return groups.reduce((sum, g) => sum + g.resources.length, 0)
}

const namespaces = (count: number) => `${count} ${count === 1 ? 'namespace' : 'namespaces'}`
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
          <span v-if="report" class="text-xs text-muted-foreground">{{ namespaces(report.namespaceCount) }}</span>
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

      <!-- Content -->
      <div class="flex-1 overflow-auto p-4 space-y-3">
        <div v-if="error" class="text-destructive p-4 text-center" data-testid="permissions-error">
          {{ error }}
        </div>
        <div v-if="loading && !report" class="flex items-center justify-center h-32">
          <RefreshCw class="size-6 animate-spin text-muted-foreground" />
        </div>

        <template v-if="report">
          <p
            v-for="notice in report.notices"
            :key="notice"
            class="text-sm text-status-warning"
            data-testid="permissions-notice"
          >
            {{ notice }}
          </p>

          <!-- Not checked: no answer in time or an error; nothing is claimed about them -->
          <div
            v-if="report.unchecked.length > 0"
            class="flex flex-wrap items-start gap-3 rounded-lg border border-border px-4 py-2 text-sm"
            data-testid="permissions-unchecked"
          >
            <NamespaceChips class="mt-1" :namespaces="report.unchecked">
              <span class="text-status-warning">{{ namespaces(report.unchecked.length) }} not checked</span>
            </NamespaceChips>
            <Button variant="outline" size="sm" :disabled="checkingRest || loading" @click="checkRest">
              <RefreshCw v-if="checkingRest" class="size-4 mr-2 animate-spin" />
              Check the rest
            </Button>
            <span v-if="restError" class="text-destructive" data-testid="permissions-rest-error">{{ restError }}</span>
          </div>

          <!-- Cluster-wide -->
          <section class="border border-border rounded-lg" data-testid="permissions-cluster-wide">
            <header class="px-4 py-2">
              <h2 class="font-medium">Cluster-wide</h2>
              <p class="text-xs text-muted-foreground">These hold in every namespace, and for resources that have none.</p>
              <p v-if="report.incomplete" class="text-xs text-status-warning" data-testid="permissions-incomplete">
                The cluster did not name every rule, so you may have more permissions than shown here, for example from your cloud's IAM.
              </p>
            </header>
            <div class="px-4 pb-4">
              <div v-if="report.clusterWide.length > 0" class="flex flex-wrap gap-3">
                <PermissionGroupCard
                  v-for="group in report.clusterWide"
                  :key="group.verbs.join(',')"
                  :group="group"
                />
              </div>
              <p v-else class="text-sm text-muted-foreground">No cluster-wide permissions</p>

              <NamespaceChips
                v-if="report.withoutOwn.length > 0"
                class="mt-3 text-muted-foreground"
                :namespaces="report.withoutOwn"
                data-testid="permissions-without-own"
              >
                and {{ namespaces(report.withoutOwn.length) }} with no permissions of {{ report.withoutOwn.length === 1 ? 'its' : 'their' }} own
              </NamespaceChips>
            </div>
          </section>

          <!-- Namespaces with permissions of their own, equal ones together -->
          <div
            v-for="group in report.groups"
            :key="group.fingerprint"
            class="border border-border rounded-lg"
            data-testid="permissions-group"
          >
            <button
              class="w-full text-left px-4 py-2 hover:bg-muted/50"
              :aria-expanded="expandedGroups.has(group.fingerprint)"
              @click="toggleGroup(group.fingerprint)"
            >
              <div class="flex items-start justify-between gap-4">
                <div class="flex items-start gap-2 min-w-0">
                  <component
                    :is="expandedGroups.has(group.fingerprint) ? ChevronDown : ChevronRight"
                    class="size-4 mt-0.5 shrink-0"
                  />
                  <NamespaceChips :namespaces="group.namespaces" />
                </div>
                <span class="text-sm text-muted-foreground shrink-0">
                  {{ countResources(group.verbSets) }} resources
                </span>
              </div>
            </button>

            <!-- Permission cards (expanded): all that holds there, the cluster-wide ones included -->
            <div v-if="expandedGroups.has(group.fingerprint)" class="px-4 pb-4">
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
        </template>
      </div>
    </div>
  </div>
</template>
