<script setup lang="ts">
/**
 * ResourceQuotaCreatePage — the create page of a ResourceQuota: the
 * resources by section (CPU and memory, ephemeral storage, objects,
 * storage), rows for counts of other kinds, per StorageClass and other
 * resources (QuotaRowsEditor), and the scopes: the two pod pairs and the
 * priority classes. What the namespace holds is said: pods that would be
 * refused for lack of a LimitRange default (and that a LimitRange made
 * before or after the quota avoids it), and the other quotas, which apply
 * too. In the frame every create page shares
 * (CreatePageShell). State: useQuotaForm.
 */
import { computed, watch } from 'vue'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import ChipListField from './ChipListField.vue'
import QuotaRowsEditor from './QuotaRowsEditor.vue'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { useQuotaForm } from '../../composables/useQuotaForm'
import { pageModel } from '../../composables/useCreatePage'
import { MAX_NAMES, pickerProblem } from '../../composables/usePickerList'
import type { CreateTarget } from '../../createForm/createTargets'
import {
  BEST_EFFORT_CHOICES, HARD_PATH, LIMIT_RANGE_NOTE, PRIORITY_CHOICES, QUOTA_SECTIONS, SCOPES_PATH, SCOPE_HINTS, SELECTOR_PATH,
  TERMINATING_CHOICES, priorityIndex, type PriorityChoice,
} from '../../createForm/quotaKinds'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useQuotaForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})
const { doc } = form

const terminating = computed({ get: () => form.terminating.value, set: (v: string) => form.setPair('terminating', v) })
const bestEffort = computed({ get: () => form.bestEffort.value, set: (v: string) => form.setPair('bestEffort', v) })
const priority = computed({ get: () => form.priority.value, set: (v: PriorityChoice) => form.setPriority(v) })
const priorityAt = computed(() => priorityIndex(doc.object))
const priorityOptions = computed(() => form.priorityClasses.names.value.map(value => ({ value })))
// The priority classes are read once the choice needs them.
watch(priority, choice => { if (choice !== 'any') form.priorityClasses.open() }, { immediate: true })

const priorityHint = computed(() => {
  const picker = form.priorityClasses
  return pickerProblem(picker.status.value) || (picker.truncated.value ? `Only the first ${MAX_NAMES} are listed; type others.` : undefined)
})

const model = pageModel(form, { dirty: form.dirty })
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <PathErrors :paths="[HARD_PATH, ['spec']]" />

    <section v-for="section in QUOTA_SECTIONS" :key="section.title" class="flex flex-col gap-2" :data-testid="`quota-section-${section.title}`">
      <h2 class="text-sm font-medium">{{ section.title }}</h2>
      <p class="text-xs text-muted-foreground">{{ section.hint }}</p>
      <div class="grid grid-cols-4 items-start gap-4">
        <DocField
          v-for="key in section.keys" :key="key.key" :path="[...HARD_PATH, key.key]" :label="key.label" type="quantity" mono
          :placeholder="key.count ? '10' : key.key.includes('cpu') ? '4' : '8Gi'"
        />
      </div>
    </section>

    <QuotaRowsEditor
      :form="form" kind="class" title="Per StorageClass" add-label="Add StorageClass row"
      hint="Storage and PVCs of one class only."
    />
    <QuotaRowsEditor
      :form="form" kind="count" title="Count of another kind" add-label="Add kind"
      hint="How many objects of a kind may exist here, as count/<plural>.<group>."
    />
    <QuotaRowsEditor
      :form="form" kind="other" title="Other resources" add-label="Add resource"
      hint="Any other quota name. An extended resource (a GPU) is counted only as requests.<name>."
    />

    <section class="flex flex-col gap-2" data-testid="quota-scopes">
      <h2 class="text-sm font-medium">Count only</h2>
      <div class="grid grid-cols-3 items-start gap-4">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm">Deadline</span>
          <ChoiceMenu v-model="terminating" wide name="Deadline" :options="TERMINATING_CHOICES" />
        </div>
        <div class="flex flex-col gap-1.5">
          <span class="text-sm">Requests and limits</span>
          <ChoiceMenu v-model="bestEffort" wide name="Requests and limits" :options="BEST_EFFORT_CHOICES" />
        </div>
        <div class="flex flex-col gap-1.5">
          <span class="text-sm">Priority</span>
          <ChoiceMenu v-model="priority" wide name="Priority" :options="PRIORITY_CHOICES" />
        </div>
      </div>
      <PathErrors :paths="[SCOPES_PATH, ['spec', 'scopeSelector'], SELECTOR_PATH]" />
      <ChipListField
        v-if="priorityAt >= 0" :path="[...SELECTOR_PATH, priorityAt, 'values']" label="Priority classes"
        :options="priorityOptions" required :hint="priorityHint" test-id="quota-priority-classes"
      />
      <ul class="flex flex-col gap-0.5 text-xs text-muted-foreground">
        <li>{{ SCOPE_HINTS.terminating }}</li>
        <li>{{ SCOPE_HINTS.bestEffort }}</li>
        <li v-if="priority !== 'any'">{{ SCOPE_HINTS.priority }}</li>
        <li>{{ SCOPE_HINTS.yaml }}</li>
      </ul>
    </section>

    <section v-if="form.defaultWarnings.value.length > 0 || form.otherQuotas.value" class="flex flex-col gap-1" data-testid="quota-notes">
      <p v-for="warning in form.defaultWarnings.value" :key="warning" class="text-xs text-status-warning">{{ warning }}</p>
      <p v-if="form.defaultWarnings.value.length > 0" class="text-xs text-muted-foreground" data-testid="quota-limitrange-note">
        {{ LIMIT_RANGE_NOTE }}
      </p>
      <p v-if="form.otherQuotas.value" class="text-xs text-muted-foreground">{{ form.otherQuotas.value }}</p>
    </section>
  </CreatePageShell>
</template>
