<!--
  CloudScopeStep — where each chosen identity lists clusters: its scopes
  (projects), listed by the cloud's CLI, plus any typed by hand, or all of
  them as the discovery finds them. Listing starts the discovery; hundreds of
  scopes take minutes, so above CONFIRM_SCOPES the wizard asks first, with
  the time it expects (for "all", from the scopes found so far).
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { Button } from '@/components/ui/button'
import ConfirmDialog from '@/components/ConfirmDialog.vue'
import { useCloudWizardStore } from './cloudWizardStore'
import { CONFIRM_SCOPES, listingTime, providerTerms } from './cloudModel'
import CloudScopeList from './CloudScopeList.vue'

const store = useCloudWizardStore()
const terms = computed(() => providerTerms(store.provider))
const confirming = ref(false)
const starting = ref(false)

const kindOf = computed(() => new Map(store.identities.map(i => [i.id, i.kind])))

async function list(): Promise<void> {
  if (store.scopeCount > CONFIRM_SCOPES && !confirming.value) {
    confirming.value = true
    return
  }
  confirming.value = false
  starting.value = true
  try {
    await store.startDiscovery()
  } finally {
    starting.value = false
  }
}
</script>

<template>
  <div class="space-y-4 px-6 py-6" data-testid="cloud-scope-step">
    <p class="text-sm text-muted-foreground">
      Choose the {{ terms.scopes.toLowerCase() }} to look for clusters in. {{ terms.scopes }} {{ terms.skippedScopes }}
      are skipped quickly.
    </p>

    <CloudScopeList
      v-for="identity in store.chosenIdentities"
      :key="identity"
      :identity="identity"
      :scopes="store.scopes[identity] ?? []"
      :chosen="store.chosenScopes[identity] ?? []"
      :all="!!store.allScopes[identity]"
      :remember="!!store.remember[identity]"
      :remembered="!!store.connectionOf(identity)"
      :loading="!!store.scopesLoading[identity]"
      :error="store.scopesErrors[identity]"
      :can-sign-in="kindOf.get(identity) !== 'service'"
      :signing-in="!!store.signingIn"
      :terms="terms"
      @update:chosen="store.setScopes(identity, $event)"
      @update:all="store.setAllScopes(identity, $event)"
      @update:remember="store.setRemember(identity, $event)"
      @add="store.addScope(identity, $event)"
      @reload="store.loadScopes(identity)"
      @sign-in="store.signIn(identity)"
    />

    <div class="flex items-center justify-end gap-3">
      <span v-if="store.scopeCount" class="text-sm text-muted-foreground" data-testid="cloud-scope-total">
        {{ store.scopeCount }} {{ store.scopeCount === 1 ? terms.scope : terms.scopes.toLowerCase() }}: {{ listingTime(store.scopeCount) }}
      </span>
      <Button :disabled="!store.canList || starting" data-testid="cloud-scopes-list-clusters" @click="list">
        List clusters
      </Button>
    </div>

    <ConfirmDialog
      v-if="confirming"
      :open="confirming"
      :title="`List clusters in ${store.scopeCount} ${terms.scopes.toLowerCase()}?`"
      :message="`Listing takes ${listingTime(store.scopeCount)}. You can stop it and go on with the clusters found by then.`"
      :resource-names="[]"
      confirm-label="List clusters"
      @update:open="confirming = $event"
      @confirm="list"
    />
  </div>
</template>
