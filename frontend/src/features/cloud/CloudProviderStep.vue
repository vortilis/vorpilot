<!--
  CloudProviderStep — the wizard's first step: a card per cloud the app
  knows, with its tools as found on this machine (version, or how to install
  one that is missing, or what goes wrong with one as found). A cloud whose
  tools are all there can be chosen. The tools are looked up again with
  Check again, after the person installed something; while a slow shell
  startup file still holds them, a line says so (CloudShellWait). Below, the identities
  remembered for sync, of every cloud (each listing all its scopes or its
  own, which can be switched, or forgotten), and the clusters the person
  ignores with what that does, each of which can stop being ignored.
-->
<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { AlertTriangle, CheckCircle2, RefreshCw, Trash2, XCircle } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import type { backend } from '../../../wailsjs/go/models'
import { useCloudWizardStore } from './cloudWizardStore'
import { providerTerms } from './cloudModel'
import CloudIgnoreButton from './CloudIgnoreButton.vue'
import CloudShellWait from './CloudShellWait.vue'

const store = useCloudWizardStore()

/** A cloud's name as its card shows it. */
const labels = computed(() => new Map((store.tools ?? []).map(t => [t.provider, t.label])))

/** What a connection lists, in its cloud's words. */
function listed(c: backend.CloudConnection): string {
  const terms = providerTerms(c.provider)
  const own = c.scopes ?? []
  if (c.allScopes) return own.length ? `all ${terms.scopes.toLowerCase()} and ${own.join(', ')}` : `all ${terms.scopes.toLowerCase()}`
  return own.join(', ')
}

onMounted(() => {
  if (!store.tools && !store.toolsLoading) void store.loadTools()
  void store.loadIgnored()
  void store.loadConnections()
})
</script>

<template>
  <div class="space-y-4 px-6 py-6" data-testid="cloud-provider-step">
    <div class="flex items-center gap-2">
      <p class="flex-1 text-sm text-muted-foreground">
        The cloud's own command-line tools list your clusters and write their entries; VorPilot runs them on this machine
        as you, and the entries keep working with kubectl without VorPilot.
      </p>
      <Button variant="outline" size="sm" :disabled="store.toolsLoading" data-testid="cloud-tools-refresh" @click="store.loadTools">
        <RefreshCw class="mr-2 size-4" :class="{ 'animate-spin': store.toolsLoading }" />
        Check again
      </Button>
    </div>

    <CloudShellWait />
    <p v-if="!store.tools" class="text-sm text-muted-foreground">Looking for the tools...</p>

    <div v-else class="grid gap-4 md:grid-cols-2">
      <div
        v-for="cloud in store.tools"
        :key="cloud.provider"
        class="space-y-3 rounded-lg border p-4"
        :data-testid="`cloud-provider-${cloud.provider}`"
      >
        <p class="font-medium">{{ cloud.label }}</p>
        <ul class="space-y-2 text-sm">
          <li v-for="tool in cloud.tools" :key="tool.name" class="space-y-1">
            <p class="flex items-center gap-1.5">
              <CheckCircle2 v-if="tool.found && !tool.warning" class="size-4 shrink-0 text-status-success" />
              <AlertTriangle v-else-if="tool.found" class="size-4 shrink-0 text-status-warning" />
              <XCircle v-else class="size-4 shrink-0 text-status-error" />
              <span class="font-mono text-xs">{{ tool.name }}</span>
              <span v-if="tool.version" class="text-xs text-muted-foreground">{{ tool.version }}</span>
              <span v-if="!tool.found" class="text-xs text-muted-foreground">not found</span>
            </p>
            <p v-if="!tool.found && tool.hint" class="pl-5 text-xs text-muted-foreground" data-testid="cloud-tool-hint">{{ tool.hint }}</p>
            <p v-if="tool.warning" class="pl-5 text-xs text-status-warning" data-testid="cloud-tool-warning">{{ tool.warning }}</p>
          </li>
        </ul>
        <Button
          size="sm"
          :disabled="!cloud.ready"
          :data-testid="`cloud-provider-choose-${cloud.provider}`"
          @click="store.chooseProvider(cloud.provider)"
        >
          Use {{ cloud.label }}
        </Button>
      </div>
    </div>

    <section v-if="store.connections.length" class="space-y-2" data-testid="cloud-connections">
      <p class="text-sm font-medium">Remembered for sync</p>
      <p class="text-xs text-muted-foreground">
        Sync cloud clusters, on the Kubeconfig page, lists these again and offers the clusters no file holds yet.
      </p>
      <ul class="divide-y rounded-lg border text-sm">
        <li
          v-for="c in store.connections"
          :key="`${c.provider}\n${c.identity}`"
          class="flex items-center gap-3 px-4 py-1.5"
          :data-testid="`cloud-connection-${c.identity}`"
        >
          <span class="min-w-0 flex-1 truncate">
            <span class="font-medium">{{ c.identity }}</span>
            <span class="ml-2 text-xs text-muted-foreground">{{ listed(c) }}</span>
          </span>
          <span class="text-xs text-muted-foreground">{{ labels.get(c.provider) ?? providerTerms(c.provider).label }}</span>
          <label class="flex items-center gap-1.5 text-xs" :title="(c.scopes ?? []).length ? '' : 'It has no scopes of its own'">
            <Checkbox
              :model-value="c.allScopes"
              :disabled="c.allScopes && !(c.scopes ?? []).length"
              :data-testid="`cloud-connection-all-${c.identity}`"
              @update:model-value="(v: boolean | 'indeterminate') => store.setConnectionAll(c, v === true)"
            />
            All, and new ones
          </label>
          <Button
            variant="ghost"
            size="sm"
            class="h-7 text-xs"
            :data-testid="`cloud-connection-forget-${c.identity}`"
            @click="store.removeConnection(c)"
          >
            <Trash2 class="mr-1 size-3.5" />
            Forget
          </Button>
        </li>
      </ul>
    </section>

    <section v-if="store.ignored.length" class="space-y-2" data-testid="cloud-ignored">
      <p class="text-sm font-medium">Ignored clusters</p>
      <p class="text-xs text-muted-foreground">
        Listed with a mark, and left out when you choose all; Sync cloud clusters does not offer them as new. Ignored for
        every account or profile that lists them. Entries already in a kubeconfig file stay and are still synced.
      </p>
      <ul class="divide-y rounded-lg border text-sm">
        <li
          v-for="cluster in store.ignored"
          :key="`${cluster.provider}\n${cluster.id}`"
          class="flex items-center gap-3 px-4 py-1.5"
          :data-testid="`cloud-ignored-${cluster.name}`"
        >
          <span class="min-w-0 flex-1 truncate font-medium" :title="cluster.id">{{ cluster.name || cluster.id }}</span>
          <span class="text-xs text-muted-foreground">{{ labels.get(cluster.provider) ?? cluster.provider }}</span>
          <span class="text-xs text-muted-foreground">{{ cluster.region }}</span>
          <CloudIgnoreButton
            :ignored="true"
            :disabled="store.ignoringOf(cluster.provider, cluster.id)"
            :data-testid="`cloud-unignore-${cluster.name}`"
            @click="store.setIgnored(cluster, false)"
          />
        </li>
      </ul>
    </section>
  </div>
</template>
