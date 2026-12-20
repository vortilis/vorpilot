<script setup lang="ts">
/**
 * BindingCreatePage — the create page of a RoleBinding or a
 * ClusterRoleBinding (rbac.authorization.k8s.io/v1). The role it binds: a
 * Role of the namespace or a ClusterRole (a ClusterRoleBinding takes only a
 * ClusterRole), picked or typed, with its rules as read now and what a
 * RoleBinding does not grant of a ClusterRole; it cannot be changed later.
 * The subjects (SubjectEditor): ServiceAccounts, Users, Groups. What is risky
 * — the role's rules, subjects anyone can be — shows above Create
 * (RiskSummary); a subject that needs no sign-in at all also needs the "I
 * understand" checkbox. The server's RBAC refusals are said in plain text,
 * and a role that is not there lands on its name. In the frame every create
 * page shares (CreatePageShell). State: useBindingForm.
 */
import { computed, ref } from 'vue'
import { Plus } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import RiskSummary from './RiskSummary.vue'
import RuleSummary from './RuleSummary.vue'
import SubjectEditor from './SubjectEditor.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { UNDERSTAND_ID, useBindingForm } from '../../composables/useBindingForm'
import { pageModel } from '../../composables/useCreatePage'
import { getAt } from '../../createForm/objectPath'
import { keyedElements } from '../../createForm/itemIds'
import { ROLE_REF_KINDS, ROLE_REF_PATH, SUBJECTS_PATH, UNDERSTAND_KEY, type RoleRefKind } from '../../createForm/bindingKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useBindingForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  subjectNamespace: props.startNamespace,
})
const { doc } = form

const roleKind = computed({
  get: () => form.role.value.kind,
  set: (next: RoleRefKind) => form.chooseRoleKind(next),
})
const subjectRows = computed(() => keyedElements(getAt(doc.object, SUBJECTS_PATH)))
/** The bound role's rules: the first ten, "+N" for all (the built-in edit has some thirty). */
const RULES_SHOWN = 10
const rules = computed(() => form.facts.value?.rules ?? [])
const allRules = ref(false)
const shownRules = computed(() => (allRules.value ? rules.value : rules.value.slice(0, RULES_SHOWN)))

const model = pageModel(form, { showFirstError: form.showFirstError, dropFollowed: form.dropFollowed })
</script>

<template>
  <CreatePageShell
    :cluster-id="clusterId" :target="target" :model="model"
    :name-hint="form.nameWarning.value ?? undefined"
  >
    <section class="flex flex-col gap-2" data-testid="binding-role">
      <h2 class="text-sm font-medium">Role</h2>
      <PathErrors :paths="[ROLE_REF_PATH]" />
      <div class="grid grid-cols-3 items-start gap-4">
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium">Kind</span>
          <ChoiceMenu v-if="form.kind === 'RoleBinding'" v-model="roleKind" name="Role kind" wide :options="ROLE_REF_KINDS" />
          <span v-else class="flex h-9 items-center text-sm">ClusterRole</span>
        </div>
        <div class="col-span-2">
          <ObjectPicker
            :key="roleKind" :path="[...ROLE_REF_PATH, 'name']" :label="roleKind" :picker="form.pickers[roleKind]" required
            page-says-missing
            hint="Can't be changed after the binding is created."
          />
        </div>
      </div>
      <div v-if="rules.length > 0" class="flex flex-col items-start gap-0.5" data-testid="binding-role-rules">
        <RuleSummary v-for="(rule, index) in shownRules" :key="index" :rule="rule" />
        <button
          v-if="rules.length > RULES_SHOWN" type="button" class="text-xs text-muted-foreground underline-offset-2 hover:underline"
          data-testid="binding-rules-more" @click="allRules = !allRules"
        >
          {{ allRules ? 'Less' : `+${rules.length - RULES_SHOWN}` }}
        </button>
      </div>
      <p v-else-if="form.facts.value" class="text-xs text-muted-foreground">This role has no rules now: it grants nothing.</p>
      <p v-for="hint in form.roleNotes.value.hints" :key="hint" class="text-xs text-muted-foreground" data-testid="binding-role-hint">
        {{ hint }}
      </p>
      <p v-for="warning in form.roleNotes.value.warnings" :key="warning" class="text-xs text-status-warning" data-testid="binding-role-warning">
        {{ warning }}
      </p>
    </section>

    <section class="flex flex-col gap-3" data-testid="binding-subjects">
      <h2 class="text-sm font-medium">Subjects</h2>
      <PathErrors :paths="[SUBJECTS_PATH]" />
      <SubjectEditor v-for="row in subjectRows" :key="row.key" :form="form" :index="row.index" :cluster-id="clusterId" />
      <p v-if="form.noSubjects.value" class="text-xs text-status-warning" data-testid="binding-no-subjects">
        Grants nothing until a subject is added.
      </p>
      <Button variant="outline" size="sm" class="self-start" data-testid="add-subject" @click="form.addSubject">
        <Plus class="size-3.5" />
        Add subject
      </Button>
      <div v-if="form.anonymous.value" :id="UNDERSTAND_ID" class="flex flex-col gap-1" data-testid="binding-understand">
        <label class="flex items-center gap-2 text-sm">
          <Checkbox
            :model-value="form.understood.value" data-testid="understand"
            @update:model-value="on => form.setUnderstood(on === true)"
          />
          I understand anyone can use these permissions, without signing in.
        </label>
        <p v-if="doc.errors[UNDERSTAND_KEY]" class="text-xs text-destructive">{{ doc.errors[UNDERSTAND_KEY] }}</p>
      </div>
    </section>

    <template v-if="form.risks.value.length > 0" #risks>
      <RiskSummary :risks="form.risks.value" />
    </template>
  </CreatePageShell>
</template>
