<script setup lang="ts">
/**
 * LifecycleEditor — a container's hooks: what runs right after it starts
 * (postStart) and before it is stopped (preStop): a command, an HTTP GET, or a
 * pause (where the cluster runs it: sleep is on from 1.30). Each is added on
 * purpose; one added but given nothing to run is reported before any call.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import HandlerEditor from './HandlerEditor.vue'
import OtherFields from './OtherFields.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { removeField, writeValue } from '../../createForm/formDoc'
import { getAt, type Path } from '../../createForm/objectPath'
import { HOOK_HANDLERS, handlerOf, hookChoices } from '../../createForm/variants'
import { HOOKS, hookOwned } from '../../createForm/workloadOwnership'
import type { WorkloadSchema } from '../../composables/useWorkloadForm'

const props = defineProps<{
  /** The container. */
  path: Path
  schema: WorkloadSchema | null
  sleepSupported: boolean
}>()

const { doc } = inject(FORM_DOC)!

const LABELS: Record<(typeof HOOKS)[number], { title: string; hint: string }> = {
  postStart: { title: 'After start', hint: 'Runs right after the container starts' },
  preStop: { title: 'Before stop', hint: 'Runs before the container is stopped; the pod waits for it' },
}

const options = computed(() => hookChoices(props.sleepSupported))

const hookPath = (hook: string): Path => [...props.path, 'lifecycle', hook]
</script>

<template>
  <div class="flex flex-col gap-3">
    <div class="text-sm font-medium">Hooks</div>
    <template v-for="hook in HOOKS" :key="hook">
      <div v-if="getAt(doc.object, hookPath(hook)) !== undefined" class="flex flex-col gap-3 rounded-md bg-muted/40 p-3" :data-testid="`hook-${hook}`">
        <div class="flex items-center justify-between">
          <div>
            <div class="text-sm font-medium">{{ LABELS[hook].title }}</div>
            <p class="text-xs text-muted-foreground">{{ LABELS[hook].hint }}</p>
          </div>
          <Button variant="ghost" size="icon" class="size-7" :title="`Remove the ${LABELS[hook].title.toLowerCase()} hook`" @click="removeField(doc, hookPath(hook))">
            <X class="size-4" />
          </Button>
        </div>
        <HandlerEditor :path="hookPath(hook)" :handlers="HOOK_HANDLERS" :options="options" label="Run" />
        <!-- Also shows an error on the hook itself ("Choose what to run"). -->
        <OtherFields :path="hookPath(hook)" :owned="hookOwned(handlerOf(doc, hookPath(hook), HOOK_HANDLERS))" :schema="schema" />
      </div>
    </template>
    <div class="flex flex-wrap gap-2">
      <template v-for="hook in HOOKS" :key="hook">
        <Button v-if="getAt(doc.object, hookPath(hook)) === undefined" variant="outline" size="sm" @click="writeValue(doc, hookPath(hook), {})">
          <Plus class="size-3.5" />
          {{ LABELS[hook].title }}
        </Button>
      </template>
    </div>
  </div>
</template>
