<!--
  CloudIgnoreButton — Ignore, or Stop ignoring, a cluster, with what that
  does on hover or focus: the word alone does not say that ignoring only
  stops a cluster being offered (as new by the sync, and by "choose all" in
  the wizard), that what is already written stays and is still synced, or
  where it is undone. Its own TooltipProvider, so it works on any page.
  Attributes (a data-testid) go to the button.
-->
<script setup lang="ts">
import { Eye, EyeOff } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'

defineOptions({ inheritAttrs: false })

defineProps<{
  ignored: boolean
  disabled?: boolean
}>()

const emit = defineEmits<{ click: [] }>()
</script>

<template>
  <TooltipProvider>
    <Tooltip :delay-duration="300">
      <TooltipTrigger as-child>
        <Button
          v-bind="$attrs"
          variant="ghost"
          size="sm"
          class="h-7 whitespace-nowrap text-xs"
          :disabled="disabled"
          @click="emit('click')"
        >
          <component :is="ignored ? Eye : EyeOff" class="mr-1 size-3.5" />
          {{ ignored ? 'Stop ignoring' : 'Ignore' }}
        </Button>
      </TooltipTrigger>
      <TooltipContent side="left" class="max-w-xs space-y-1 text-left" data-testid="cloud-ignore-hint">
        <template v-if="ignored">
          <p>Sync cloud clusters offers this cluster as new again, and choosing all in Add from cloud takes it in.</p>
        </template>
        <template v-else>
          <p>Sync cloud clusters stops offering this cluster as new, and choosing all in Add from cloud leaves it out.</p>
          <p>Entries already in a kubeconfig file stay and are still synced.</p>
          <p>You can stop ignoring it on the first step of Add from cloud.</p>
        </template>
      </TooltipContent>
    </Tooltip>
  </TooltipProvider>
</template>
