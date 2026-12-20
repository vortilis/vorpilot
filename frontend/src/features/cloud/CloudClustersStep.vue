<!--
  CloudClustersStep — the discovery: its progress (CloudProgress) above the
  clusters found so far (CloudClusterTable), chosen, or ignored, while the
  rest is still listed. Next waits for the listing to end; "Stop listing and
  continue" cancels what is left and goes on with what was found.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { Button } from '@/components/ui/button'
import type { backend } from '../../../wailsjs/go/models'
import { useCloudWizardStore } from './cloudWizardStore'
import { providerTerms } from './cloudModel'
import CloudProgress from './CloudProgress.vue'
import CloudClusterTable from './CloudClusterTable.vue'

const store = useCloudWizardStore()
const terms = computed(() => providerTerms(store.provider))
const kindOf = computed(() => new Map(store.identities.map(i => [i.id, i.kind])))
const running = computed(() => store.discoveryRunning)
</script>

<template>
  <div class="space-y-4 px-6 py-6" data-testid="cloud-clusters-step">
    <p v-if="!store.discovery" class="text-sm text-muted-foreground">Starting...</p>
    <template v-else>
      <CloudProgress
        :snapshot="store.discovery"
        :live="!store.discoveryGone"
        :terms="terms"
        :sign-in-allowed="(identity: string) => kindOf.get(identity) !== 'service'"
        :signing-in="store.signingIn"
        @cancel="store.cancelIdentity"
        @retry="store.retry"
        @sign-in="store.signIn"
      />

      <CloudClusterTable
        v-if="store.clusters.length"
        :clusters="store.clusters"
        :selected="store.selected"
        :terms="terms"
        :ignoring="(c: backend.CloudCluster) => store.ignoringOf(c.provider, c.id)"
        @update:selected="store.setSelected"
        @ignore="(c: backend.CloudCluster, on: boolean) => store.setIgnored(c, on)"
      />
      <p v-else-if="!running" class="text-sm text-muted-foreground" data-testid="cloud-clusters-none">
        No cluster was found.
      </p>
    </template>

    <div class="flex items-center justify-end gap-3">
      <span class="text-sm text-muted-foreground" data-testid="cloud-clusters-chosen">{{ store.selected.length }} chosen</span>
      <Button
        v-if="running"
        variant="outline"
        :disabled="store.selected.length === 0"
        data-testid="cloud-stop-and-continue"
        @click="store.stopAndContinue"
      >
        Stop listing and continue
      </Button>
      <Button
        :disabled="running || store.selected.length === 0"
        data-testid="cloud-clusters-next"
        @click="store.step = 'write'"
      >
        Next: write
      </Button>
    </div>
  </div>
</template>
