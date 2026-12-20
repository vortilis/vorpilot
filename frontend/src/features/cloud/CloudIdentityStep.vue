<!--
  CloudIdentityStep — who lists the clusters: the identities the cloud's CLI
  holds, those signing in in the browser first, the others (service accounts,
  AWS keys and roles) in a group of their own, each with what the CLI's
  configuration changes about it (notes) and the sign-in group it shares (an
  AWS SSO session); above them, the cloud's notes on what it does not list.
  Any number can be chosen; the default (the one the shell uses) is chosen
  first. A person can sign in again from here (the browser opens); the others
  sign in outside the wizard. A running sign-in can be cancelled from its row
  or from the page's sign-in line, and is when the page goes.
-->
<script setup lang="ts">
import { computed } from 'vue'
import { LogIn, RefreshCw } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { useCloudWizardStore } from './cloudWizardStore'
import { providerTerms } from './cloudModel'
import type { backend } from '../../../wailsjs/go/models'

const store = useCloudWizardStore()
const terms = computed(() => providerTerms(store.provider))
const people = computed(() => store.identities.filter(i => i.kind !== 'service'))
const services = computed(() => store.identities.filter(i => i.kind === 'service'))
const groups = computed(() => [
  { id: 'people', title: '', items: people.value },
  { id: 'services', title: terms.value.serviceGroup, items: services.value },
].filter(g => g.items.length > 0))

function chosen(identity: backend.CloudIdentity): boolean {
  return store.chosenIdentities.includes(identity.id)
}
</script>

<template>
  <div class="space-y-4 px-6 py-6" data-testid="cloud-identity-step">
    <div class="flex items-center gap-2">
      <p class="flex-1 text-sm text-muted-foreground">
        Choose the {{ terms.identities.toLowerCase() }} to list clusters with. Each entry is pinned to the {{ terms.identity }}
        that listed it. {{ terms.identityNote }}
      </p>
      <Button variant="outline" size="sm" :disabled="store.identitiesLoading" data-testid="cloud-identities-refresh" @click="store.loadIdentities">
        <RefreshCw class="mr-2 size-4" :class="{ 'animate-spin': store.identitiesLoading }" />
        Refresh
      </Button>
    </div>

    <p
      v-for="note in store.identityNotes"
      :key="note"
      class="rounded-md border border-status-warning/40 px-3 py-2 text-sm text-status-warning"
      data-testid="cloud-identities-note"
    >
      {{ note }}
    </p>

    <p v-if="store.identitiesError" class="text-sm text-status-error" data-testid="cloud-identities-error">{{ store.identitiesError }}</p>
    <p v-else-if="store.identitiesLoading && store.identities.length === 0" class="text-sm text-muted-foreground">Loading...</p>
    <p
      v-else-if="store.identities.length === 0"
      class="text-sm text-muted-foreground"
      data-testid="cloud-identities-empty"
    >
      The CLI holds no {{ terms.identity }}. Add one in a terminal<template v-if="terms.setUp"> ({{ terms.setUp }})</template>,
      then Refresh.
    </p>

    <section v-for="group in groups" :key="group.id" class="space-y-2">
      <h2 v-if="group.title" class="text-xs font-medium uppercase text-muted-foreground">{{ group.title }}</h2>
      <ul class="divide-y rounded-lg border">
        <li
          v-for="identity in group.items"
          :key="identity.id"
          class="flex items-start gap-3 px-4 py-3"
          :data-testid="`cloud-identity-${identity.id}`"
        >
          <Checkbox
            :id="`cloud-identity-check-${identity.id}`"
            class="mt-0.5"
            :model-value="chosen(identity)"
            @update:model-value="(v: boolean | 'indeterminate') => store.setIdentity(identity.id, v === true)"
          />
          <label :for="`cloud-identity-check-${identity.id}`" class="min-w-0 flex-1 cursor-pointer space-y-0.5 text-sm">
            <span class="flex items-center gap-2">
              <span class="truncate font-medium">{{ identity.label }}</span>
              <span v-if="identity.default" class="rounded-xs border px-1.5 text-xs text-muted-foreground">default</span>
            </span>
            <span v-if="identity.signInGroup" class="block text-xs text-muted-foreground" data-testid="cloud-identity-group">
              Signs in with {{ identity.signInGroup }}
            </span>
            <span v-for="note in identity.notes ?? []" :key="note" class="block text-xs text-status-warning">{{ note }}</span>
            <span v-if="identity.kind === 'service'" class="block text-xs text-muted-foreground">{{ terms.serviceNote }}</span>
            <span v-if="store.signInErrors[identity.id]" class="block text-xs text-status-error" data-testid="cloud-sign-in-error">
              {{ store.signInErrors[identity.id] }}
            </span>
          </label>
          <template v-if="identity.kind !== 'service'">
            <Button
              v-if="store.signingIn === identity.id"
              variant="ghost"
              size="sm"
              data-testid="cloud-sign-in-cancel"
              @click="store.cancelSignIn"
            >
              Cancel sign-in
            </Button>
            <Button
              v-else
              variant="outline"
              size="sm"
              :disabled="!!store.signingIn"
              :data-testid="`cloud-sign-in-${identity.id}`"
              @click="store.signIn(identity.id)"
            >
              <LogIn class="mr-2 size-4" />
              Sign in
            </Button>
          </template>
        </li>
      </ul>
    </section>

    <div class="flex justify-end">
      <Button :disabled="store.chosenIdentities.length === 0" data-testid="cloud-identities-next" @click="store.openScopes">
        Next: {{ terms.scopes.toLowerCase() }}
      </Button>
    </div>
  </div>
</template>
