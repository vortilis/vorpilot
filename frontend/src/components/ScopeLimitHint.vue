<script setup lang="ts">
/**
 * ScopeLimitHint — why a namespace list stopped short: an info
 * button whose popover explains a hub limit. An admin gets the variable, its
 * value when known, and a link to where the deployment's settings are, when
 * the extension names that place (extensions/types.ts hubSettingsLink);
 * everybody else gets what they can do about it, without names they cannot
 * act on — on Desktop, where the limit applies too, without "ask your admin".
 * A popover rather than a tooltip so the link is reachable from the keyboard.
 */
import { computed } from 'vue'
import { Info } from 'lucide-vue-next'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { isDesktopMode } from '@/composables/usePlatform'
import { extension } from '@/extensions/registry'

const { limit, admin, kind } = defineProps<{
  /** namespaces: an "All namespaces" list cut; candidates: namespaces left unchecked. */
  kind: 'namespaces' | 'candidates'
  admin: boolean
  /** The limit in use, when the caller knows it. */
  limit?: number
}>()

const variable = computed(() =>
  kind === 'namespaces' ? 'SCOUT_ACCESS_SCOPE_MAX_NAMESPACES' : 'SCOUT_ACCESS_SCOPE_MAX_CANDIDATES',
)

// Desktop has no VorPilot admin to ask: the advice stops at what the user can do.
const desktop = isDesktopMode()
const settingsLink = extension().hubSettingsLink

const userText = computed(() => {
  if (kind === 'namespaces') {
    const shown = limit === undefined ? 'only some' : `the first ${limit}`
    return `This list shows ${shown} of the namespaces you can read. Choose a namespace in the selector to see its resources` +
      (desktop ? '.' : ', or ask your VorPilot admin to raise the limit.')
  }
  return 'Some namespaces you can read may be missing from this list.' +
    (desktop ? '' : ' Ask your VorPilot admin to raise the limit.')
})
</script>

<template>
  <Popover>
    <PopoverTrigger as-child>
      <button
        type="button"
        class="inline-flex items-center text-status-warning hover:opacity-80"
        :aria-label="admin ? `Limited by ${variable}` : 'Why the list is limited'"
        data-testid="scope-limit-hint"
      >
        <Info class="size-3.5" />
      </button>
    </PopoverTrigger>
    <PopoverContent class="w-auto max-w-sm text-sm" align="center" :side-offset="4">
      <template v-if="admin">
        <p>
          Limited by <code>{{ variable }}</code><template v-if="limit !== undefined"> ({{ limit }})</template>.
        </p>
        <RouterLink
          v-if="settingsLink"
          :to="settingsLink.to"
          class="mt-1 inline-block text-primary underline-offset-2 hover:underline"
          data-testid="scope-limit-hint-link"
        >
          {{ settingsLink.label }}
        </RouterLink>
      </template>
      <p v-else data-testid="scope-limit-hint-user">{{ userText }}</p>
    </PopoverContent>
  </Popover>
</template>
