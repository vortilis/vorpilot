<!--
  CloudSyncFinding — what a sync found, to choose from: entries whose
  cluster's address or CA changed (chosen at first), clusters a connection
  sees that no file holds (not chosen, under a line that says what they are;
  each can be ignored, CloudIgnoreButton saying what that does, and one whose
  entry would hold a secret needs consent), entries whose cluster is gone
  (not chosen; choosing one says what it has open in the app), and the
  entries it could not check, with the reason. Where new clusters go is asked
  once one is chosen.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { deleteWarnings } from '@/features/kubeconfig/kubeconfigEdit'
import { useClusterImpact } from '@/features/kubeconfig/useClusterImpact'
import type { backend } from '../../../wailsjs/go/models'
import { useCloudSyncStore, type SyncGroup } from './cloudSyncStore'
import type { WizardTarget } from './cloudWizardStore'
import { providerTerms } from './cloudModel'
import { CLOUD_TARGETS } from './cloudTargets'
import CloudIgnoreButton from './CloudIgnoreButton.vue'

const store = useCloudSyncStore()
const clusterImpact = useClusterImpact()
const found = computed(() => store.found)

function isChosen(group: SyncGroup, key: string): boolean {
  return store.chosen[group].includes(key)
}

function where(e: backend.CloudSyncEntry): string {
  return `${providerTerms(e.provider).label} · ${e.identity} · ${e.scope}`
}

function fileNames(files: string[]): string {
  return files.map(f => f.split(/[\\/]/).pop()).join(', ')
}

/** What deleting the chosen gone entries closes or leaves in the app. */
const goneWarnings = computed(() => {
  const contexts = (found.value?.gone ?? []).filter(e => isChosen('delete', e.key)).flatMap(e => e.contexts)
  return contexts.length ? deleteWarnings(contexts, clusterImpact, '') : []
})
</script>

<template>
  <div v-if="found" class="space-y-5" data-testid="cloud-sync-finding">
    <p class="text-sm text-muted-foreground" data-testid="cloud-sync-summary">
      {{ found.inSync }} {{ found.inSync === 1 ? 'entry is' : 'entries are' }} as the clouds have them.
      <template v-if="!found.changed.length && !store.newClusters.length && !found.gone.length">Nothing to change.</template>
    </p>

    <section v-if="found.changed.length" class="space-y-2" data-testid="cloud-sync-changed">
      <h2 class="text-sm font-medium">Changed in the cloud</h2>
      <ul class="divide-y rounded-lg border text-sm">
        <li v-for="e in found.changed" :key="e.key" class="flex items-start gap-3 px-4 py-2" :data-testid="`cloud-sync-changed-${e.name}`">
          <Checkbox
            class="mt-0.5"
            :model-value="isChosen('replace', e.key)"
            :aria-label="`Update ${e.name}`"
            @update:model-value="(v: boolean | 'indeterminate') => store.setChosen('replace', e.key, v === true)"
          />
          <span class="min-w-0 flex-1 space-y-0.5">
            <span class="block font-medium">{{ e.name }}</span>
            <span class="block text-xs text-muted-foreground">{{ where(e) }} · {{ fileNames(e.files) }}</span>
            <span class="block break-all font-mono text-xs">{{ e.server }} → {{ e.newServer }}</span>
            <span v-if="e.caChanged" class="block text-xs text-muted-foreground">and its certificate authority</span>
          </span>
        </li>
      </ul>
    </section>

    <section v-if="store.newClusters.length" class="space-y-2" data-testid="cloud-sync-new">
      <h2 class="text-sm font-medium">New in the cloud</h2>
      <p class="text-xs text-muted-foreground" data-testid="cloud-sync-new-hint">
        Clusters the clouds list that no kubeconfig file holds yet. Choose the ones to add; ignore the ones you never want offered.
      </p>
      <ul class="divide-y rounded-lg border text-sm">
        <li v-for="c in store.newClusters" :key="c.key" class="flex items-center gap-3 px-4 py-2" :data-testid="`cloud-sync-new-${c.name}`">
          <Checkbox
            :model-value="isChosen('add', c.key)"
            :disabled="!!c.needsNewerTool"
            :aria-label="`Add ${c.name}`"
            @update:model-value="(v: boolean | 'indeterminate') => store.setChosen('add', c.key, v === true)"
          />
          <span class="min-w-0 flex-1">
            <span class="block font-medium">{{ c.name }}</span>
            <span class="block text-xs text-muted-foreground">
              {{ providerTerms(c.provider).label }} · {{ c.identity }} · {{ c.scope }} · {{ c.region }}
              <template v-if="c.privateOnly"> · private endpoint only</template>
              <span v-if="c.needsNewerTool" class="text-status-warning"> · needs {{ c.needsNewerTool }}</span>
            </span>
          </span>
          <label v-if="c.staticCredentials && isChosen('add', c.key)" class="flex items-center gap-1.5 text-xs">
            <Checkbox
              :model-value="store.consent.includes(c.key)"
              @update:model-value="(v: boolean | 'indeterminate') => store.setConsent(c.key, v === true)"
            />
            Write its secret into the file
          </label>
          <CloudIgnoreButton :ignored="false" :data-testid="`cloud-sync-ignore-${c.name}`" @click="store.ignore(c)" />
        </li>
      </ul>
      <div v-if="store.chosen.add.length" class="space-y-1">
        <p class="text-xs text-muted-foreground">New clusters go into</p>
        <RadioGroup
          :model-value="store.target"
          class="space-y-1"
          data-testid="cloud-sync-target"
          @update:model-value="(v) => { store.target = v as WizardTarget }"
        >
          <div v-for="option in CLOUD_TARGETS" :key="option.value" class="flex items-start gap-2">
            <RadioGroupItem :id="`cloud-sync-target-${option.value}`" :value="option.value" class="mt-0.5" />
            <Label :for="`cloud-sync-target-${option.value}`" class="cursor-pointer space-y-0.5 font-normal">
              <span class="block font-mono text-xs">{{ option.path }}</span>
              <span class="block text-xs text-muted-foreground">{{ option.detail }}</span>
            </Label>
          </div>
        </RadioGroup>
      </div>
    </section>

    <section v-if="found.gone.length" class="space-y-2" data-testid="cloud-sync-gone">
      <h2 class="text-sm font-medium">Gone from the cloud</h2>
      <ul class="divide-y rounded-lg border text-sm">
        <li v-for="e in found.gone" :key="e.key" class="flex items-start gap-3 px-4 py-2" :data-testid="`cloud-sync-gone-${e.name}`">
          <Checkbox
            class="mt-0.5"
            :model-value="isChosen('delete', e.key)"
            :aria-label="`Delete ${e.name}`"
            @update:model-value="(v: boolean | 'indeterminate') => store.setChosen('delete', e.key, v === true)"
          />
          <span class="min-w-0 flex-1">
            <span class="block font-medium">{{ e.name }}</span>
            <span class="block text-xs text-muted-foreground">{{ where(e) }} · {{ fileNames(e.files) }}</span>
          </span>
        </li>
      </ul>
      <ul v-if="goneWarnings.length" class="space-y-0.5 text-xs text-status-warning" data-testid="cloud-sync-gone-warnings">
        <li v-for="warning in goneWarnings" :key="warning">{{ warning }}</li>
      </ul>
    </section>

    <section v-if="found.notChecked.length" class="space-y-2" data-testid="cloud-sync-not-checked">
      <h2 class="text-sm font-medium">Not checked</h2>
      <ul class="divide-y rounded-lg border text-sm">
        <li v-for="e in found.notChecked" :key="e.key" class="px-4 py-2">
          <span class="block font-medium">{{ e.name || e.clusterId }}</span>
          <span class="block text-xs text-muted-foreground">{{ where(e) }}: {{ e.reason }}</span>
        </li>
      </ul>
    </section>
  </div>
</template>
