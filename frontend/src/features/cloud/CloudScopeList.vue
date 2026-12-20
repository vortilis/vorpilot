<!--
  CloudScopeList — one identity's scopes (projects) to choose from: a filter,
  a virtualized list with check boxes (an organisation can have thousands),
  all of the filtered ones chosen or cleared at once, and a scope typed by
  hand (one the identity sees without being able to list it). "All, and new
  ones" lists every scope the identity sees when the listing runs, so the
  list is shown all chosen and cannot be changed; a scope typed by hand still
  goes along. "Remember for sync" keeps the identity and this choice for
  later syncs, replacing the connection it has (said so). A failed list says
  why; one that needs a sign-in offers it.
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useVirtualizer } from '@tanstack/vue-virtual'
import { LogIn, Plus, RefreshCw, Search } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import type { backend } from '../../../wailsjs/go/models'
import type { CloudRefusal } from './cloudWizardStore'
import type { ProviderTerms } from './cloudModel'

const ROW_HEIGHT = 32

const props = defineProps<{
  identity: string
  scopes: backend.CloudScope[]
  chosen: string[]
  /** Every scope is listed, as the listing finds them. */
  all: boolean
  /** The identity and choice are kept for sync; remembered: it has a connection already. */
  remember: boolean
  remembered: boolean
  loading: boolean
  error?: CloudRefusal
  /** Whether a person can sign this identity in from here. */
  canSignIn: boolean
  signingIn: boolean
  terms: ProviderTerms
}>()

const emit = defineEmits<{
  'update:chosen': [ids: string[]]
  'update:all': [on: boolean]
  'update:remember': [on: boolean]
  add: [id: string]
  reload: []
  signIn: []
}>()

const filter = ref('')
const visible = computed(() => {
  const query = filter.value.trim().toLowerCase()
  if (!query) return props.scopes
  return props.scopes.filter(s => `${s.id} ${s.label} ${s.detail}`.toLowerCase().includes(query))
})
const chosenSet = computed(() => new Set(props.chosen))

const scrollRef = ref<HTMLElement | null>(null)
const virtualizer = useVirtualizer({
  get count() { return visible.value.length },
  getScrollElement: () => scrollRef.value,
  estimateSize: () => ROW_HEIGHT,
  overscan: 10,
  getItemKey: (index) => visible.value[index]?.id ?? index,
})
const rows = computed(() => virtualizer.value.getVirtualItems())
const totalSize = computed(() => virtualizer.value.getTotalSize())

function toggle(id: string, on: boolean): void {
  emit('update:chosen', on ? [...props.chosen, id] : props.chosen.filter(c => c !== id))
}

function chooseVisible(): void {
  emit('update:chosen', [...props.chosen, ...visible.value.map(s => s.id)])
}

function clearVisible(): void {
  const shown = new Set(visible.value.map(s => s.id))
  emit('update:chosen', props.chosen.filter(id => !shown.has(id)))
}

const typed = ref('')
const typedError = ref('')

function addTyped(): void {
  const id = typed.value.trim()
  if (!props.terms.scopeId.test(id)) {
    typedError.value = `Not a ${props.terms.scope} id.`
    return
  }
  typedError.value = ''
  typed.value = ''
  emit('add', id)
}
</script>

<template>
  <section class="space-y-2 rounded-lg border p-4" :data-testid="`cloud-scopes-${identity}`">
    <div class="flex items-center gap-2">
      <p class="min-w-0 flex-1 truncate text-sm font-medium">{{ identity }}</p>
      <label
        class="flex cursor-pointer items-center gap-1.5 text-xs"
        :title="`Lists every ${terms.scope} the ${terms.identity} sees when the listing runs, those added later included`"
      >
        <Checkbox
          :model-value="all"
          data-testid="cloud-scopes-all"
          @update:model-value="(v: boolean | 'indeterminate') => emit('update:all', v === true)"
        />
        All, and new ones
      </label>
      <label class="flex cursor-pointer items-center gap-1.5 text-xs" title="Sync cloud clusters on the Kubeconfig page lists it again">
        <Checkbox
          :model-value="remember"
          data-testid="cloud-scopes-remember"
          @update:model-value="(v: boolean | 'indeterminate') => emit('update:remember', v === true)"
        />
        Remember for sync
      </label>
      <span class="text-xs text-muted-foreground" data-testid="cloud-scopes-count">
        {{ all ? `all ${scopes.length} found so far` : `${chosen.length} of ${scopes.length} chosen` }}
      </span>
      <Button variant="ghost" size="sm" :disabled="loading" title="List again" @click="emit('reload')">
        <RefreshCw class="size-4" :class="{ 'animate-spin': loading }" />
      </Button>
    </div>

    <p v-if="remember && remembered" class="text-xs text-muted-foreground" data-testid="cloud-scopes-replaces">
      This replaces what sync remembers for this {{ terms.identity }}, once its sign-in is checked.
    </p>

    <div v-if="error" class="flex items-center gap-2 text-sm text-status-error" data-testid="cloud-scopes-error">
      <span class="min-w-0 flex-1">{{ error.message }}</span>
      <Button
        v-if="error.code === 'sign-in-required' && canSignIn"
        variant="outline"
        size="sm"
        :disabled="signingIn"
        data-testid="cloud-scopes-sign-in"
        @click="emit('signIn')"
      >
        <LogIn class="mr-2 size-4" />
        Sign in
      </Button>
    </div>
    <p v-else-if="loading && scopes.length === 0" class="text-sm text-muted-foreground">Listing {{ terms.scopes.toLowerCase() }}...</p>

    <template v-if="scopes.length > 0">
      <div class="flex items-center gap-2">
        <div class="relative flex-1">
          <Search class="absolute left-2 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input v-model="filter" class="h-8 pl-8" :placeholder="`Filter ${terms.scopes.toLowerCase()}`" data-testid="cloud-scopes-filter" />
        </div>
        <Button variant="outline" size="sm" :disabled="all" data-testid="cloud-scopes-choose-all" @click="chooseVisible">
          {{ filter ? 'Choose the filtered' : 'Choose all found' }}
        </Button>
        <Button variant="ghost" size="sm" :disabled="all" @click="clearVisible">Clear</Button>
      </div>
      <div ref="scrollRef" class="max-h-72 overflow-auto rounded-md border" data-testid="cloud-scopes-list">
        <div class="relative w-full" :style="{ height: `${totalSize}px` }">
          <label
            v-for="row in rows"
            :key="String(row.key)"
            class="absolute left-0 flex w-full items-center gap-2 px-3 text-sm"
            :class="all ? 'text-muted-foreground' : 'cursor-pointer hover:bg-muted/50'"
            :style="{ height: `${ROW_HEIGHT}px`, transform: `translateY(${row.start}px)` }"
            :data-testid="`cloud-scope-${visible[row.index].id}`"
          >
            <Checkbox
              :model-value="all || chosenSet.has(visible[row.index].id)"
              :disabled="all"
              @update:model-value="(v: boolean | 'indeterminate') => toggle(visible[row.index].id, v === true)"
            />
            <span class="truncate font-mono text-xs">{{ visible[row.index].id }}</span>
            <span v-if="visible[row.index].detail" class="truncate text-xs text-muted-foreground">{{ visible[row.index].detail }}</span>
          </label>
        </div>
      </div>
    </template>

    <form class="flex items-center gap-2" @submit.prevent="addTyped">
      <Input v-model="typed" class="h-8 max-w-xs font-mono text-xs" :placeholder="`${terms.scope} id`" data-testid="cloud-scope-typed" />
      <Button type="submit" variant="outline" size="sm" :disabled="!typed.trim()" data-testid="cloud-scope-add">
        <Plus class="mr-2 size-4" />
        Add {{ terms.scope }}
      </Button>
      <span v-if="typedError" class="text-xs text-status-error">{{ typedError }}</span>
    </form>
  </section>
</template>
