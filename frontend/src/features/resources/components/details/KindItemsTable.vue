<!-- vorp/frontend/src/features/resources/components/details/KindItemsTable.vue -->
<template>
  <div class="kind-items-pane" style="min-width: 0">
    <div v-if="!selected" class="state-message text-muted-foreground">
      Select a kind from the list.
    </div>

    <!-- Initial-load: loading, no prior items, no error. -->
    <div v-else-if="selected.loading && selected.items.length === 0 && !selected.error"
         class="text-muted-foreground text-sm py-2">
      Loading…
    </div>

    <!-- Error with no prior content to fall back on. -->
    <div v-else-if="selected.error && selected.items.length === 0" class="flex items-center gap-2 py-2">
      <span class="text-status-error text-sm">{{ selected.error }}</span>
      <button type="button" class="text-xs underline text-muted-foreground" @click="$emit('refresh')">
        Retry
      </button>
    </div>

    <!-- Empty (resolved, zero items). -->
    <div v-else-if="selected.items.length === 0"
         class="text-muted-foreground text-sm py-2">
      No {{ selected.kind }} resources in this namespace.
    </div>

    <template v-else>
      <!-- Inline error banner above still-visible prior content. -->
      <div v-if="selected.error" class="flex items-center gap-2 py-1">
        <span class="text-status-error text-xs">{{ selected.error }}</span>
        <button type="button" class="text-xs underline text-muted-foreground" @click="$emit('refresh')">
          Retry
        </button>
      </div>
      <table class="detail-table kind-table">
        <thead>
          <tr>
            <th class="detail-th kind-name-col">Name</th>
            <th class="detail-th kind-age-col">Age</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in selected.items" :key="item.name" class="detail-row">
            <td class="detail-td font-medium kind-name-col">
              <router-link
                :to="rowLinkTo(item.name)"
                class="resource-link"
                :title="`Open ${selected.kind}/${item.name}`"
              >{{ item.name }}</router-link>
            </td>
            <td class="detail-td font-mono text-muted-foreground kind-age-col">
              {{ ageLabel(item.creationTimestamp) }}
            </td>
          </tr>
        </tbody>
      </table>
    </template>
  </div>
</template>

<script setup lang="ts">
/**
 * KindItemsTable — detail pane of NamespaceAllResourcesView's master-detail
 * layout. Renders the selected Kind's items table (re-homed verbatim from the
 * deleted KindGroupBlock): loading / error+Retry / empty / table states, static
 * kubectl-style age (Date.now snapshot on items-identity change, no ticker), and
 * rowLinkTo (router-link to resource-detail, resourceType=kindKey,
 * query.ns=namespace). Emits refresh; parent owns fetching.
 */
import { ref, watch } from 'vue'
import { useRoute, type RouteLocationRaw } from 'vue-router'
import { formatAge } from '@/utils/formatAge'
import type { KindGroup } from '@/composables/useNamespaceAllResources'

const props = defineProps<{ selected: KindGroup | null }>()
defineEmits<{ (e: 'refresh'): void }>()

const route = useRoute()

// Dotted kindKey as resourceType (CRD-safe), ns query param.
function rowLinkTo(name: string): RouteLocationRaw {
  return {
    name: 'resource-detail',
    params: {
      cluster: route.params.cluster as string,
      resourceType: props.selected!.kindKey,
      name,
    },
    query: { ns: route.params.name as string },
  }
}

// Static age: snapshot Date.now() when the selected items reference changes
// (after a successful fetch / selection switch). No periodic tick.
const nowSnapshot = ref(Date.now())
watch(
  () => props.selected?.items,
  () => { nowSnapshot.value = Date.now() },
)

function ageLabel(ts: string | undefined): string {
  if (!ts) return '—'
  const ms = Date.parse(ts)
  if (Number.isNaN(ms)) return '—'
  return formatAge(nowSnapshot.value - ms)
}
</script>

<style scoped>
/* Fill the grid cell and scroll independently of the rail (master-detail). */
.kind-items-pane { height: 100%; overflow-y: auto; }
.kind-table { table-layout: fixed; width: 100%; }
.kind-name-col { width: auto; text-align: left; }
.kind-age-col { width: 7rem; text-align: right; }
.resource-link { color: inherit; text-decoration: none; }
.resource-link:hover {
  color: var(--foreground);
  text-decoration: underline;
  text-decoration-style: dotted;
  text-underline-offset: 2px;
  text-decoration-color: var(--muted-foreground);
}
.resource-link:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; border-radius: 2px; }
.state-message { text-align: center; padding: 24px; font-size: 0.875rem; }
</style>
