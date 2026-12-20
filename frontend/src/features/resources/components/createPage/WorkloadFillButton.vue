<script setup lang="ts">
/**
 * WorkloadFillButton — "Fill from a workload": one list of the workloads the
 * form offers, of the kinds whose lists it is given ("web (Deployment)"; the
 * lists are the form's, read when this is first opened); picking one asks the
 * form to fill from it. No typed names: a name alone does not say which kind
 * it is. A list that could not be read is said so; the others still offer
 * theirs. Used by the Service page (selector and ports) and by the
 * NetworkPolicy and PodDisruptionBudget pages (a label selector).
 */
import { computed, ref, watch } from 'vue'
import SearchSelect from '@/components/SearchSelect.vue'
import { FILL_KINDS, type FillLists, type FillSource } from '../../composables/useWorkloadFill'

const props = withDefaults(defineProps<{
  lists: FillLists
  namespace: string
  filling: boolean
  note: string
  testId?: string
}>(), { testId: 'workload-fill' })

const emit = defineEmits<{ fill: [source: FillSource, name: string] }>()

const sources = computed(() => (Object.keys(FILL_KINDS) as FillSource[]).filter(source => props.lists[source]))

const open = ref(false)
watch(open, isOpen => {
  if (isOpen) for (const source of sources.value) props.lists[source]!.open()
})

const options = computed(() => sources.value.flatMap(source =>
  props.lists[source]!.names.value.map(name => ({ value: `${source}/${name}`, label: `${name} (${FILL_KINDS[source]})` }))))
const loading = computed(() => sources.value.some(source => props.lists[source]!.status.value === 'loading'))
const listProblem = computed(() => {
  const unread = sources.value.filter(source => ['denied', 'failed'].includes(props.lists[source]!.status.value))
  if (unread.length === 0) return ''
  const kinds = unread.map(source => `${FILL_KINDS[source]}s`).join(', ')
  return unread.some(source => props.lists[source]!.status.value === 'denied')
    ? `You don't have permission to list some kinds here: ${kinds}.`
    : `Some kinds could not be listed: ${kinds}.`
})

// The pick is an action, not a value: the field goes back to its prompt.
const picked = ref('')
watch(picked, value => {
  if (!value) return
  const slash = value.indexOf('/')
  emit('fill', value.slice(0, slash) as FillSource, value.slice(slash + 1))
  picked.value = ''
})
</script>

<template>
  <div class="flex flex-col gap-1">
    <div class="w-72">
      <SearchSelect
        v-model="picked"
        v-model:open="open"
        :options="options"
        :loading="loading"
        :disabled="filling || !namespace"
        :placeholder="filling ? 'Reading the workload…' : 'Fill from a workload…'"
        empty-text="No workloads here."
        :data-testid="testId"
      />
    </div>
    <p v-if="listProblem" class="text-xs text-muted-foreground">{{ listProblem }}</p>
    <p v-if="note" class="text-xs text-status-warning" :data-testid="`${testId}-note`">{{ note }}</p>
  </div>
</template>
