<script setup lang="ts">
/**
 * RoleCreatePage — the create page of a Role or a ClusterRole
 * (rbac.authorization.k8s.io/v1). A ClusterRole has no namespace and two
 * variants: its own rules, or rules aggregated from the ClusterRoles its
 * selectors select (the controller fills them; it says how many and which
 * it selects now). Rules are cards (PolicyRuleEditor). A ClusterRole can
 * also pour its rules into the built-in view, edit and admin ("Also grant
 * to", the aggregation labels). What is risky shows above Create
 * (RiskSummary); it never stops a create. The server's RBAC refusals are
 * said in plain text: who was refused and what it lacks. In the frame every
 * create page shares (CreatePageShell). State: useRoleForm.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import LabelSelectorEditor from './LabelSelectorEditor.vue'
import PolicyRuleEditor from './PolicyRuleEditor.vue'
import RiskSummary from './RiskSummary.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { useRoleForm } from '../../composables/useRoleForm'
import { pageModel } from '../../composables/useCreatePage'
import { getAt } from '../../createForm/objectPath'
import { keyedElements } from '../../createForm/itemIds'
import { BUILT_IN_AGGREGATORS } from '../../createForm/rbacRisks'
import {
  ROLE_VARIANTS, RULES_PATH, SELECTORS_PATH, grantsTo, setGrantTo, type RoleVariant,
} from '../../createForm/roleKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useRoleForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})
const { doc } = form

const variant = computed({
  get: () => form.variant.value,
  set: (next: RoleVariant) => void form.chooseVariant(next),
})
const rules = computed(() => keyedElements(getAt(doc.object, RULES_PATH)))
const selectors = computed(() => keyedElements(getAt(doc.object, SELECTORS_PATH)))

const model = pageModel(form)
</script>

<template>
  <CreatePageShell
    :cluster-id="clusterId" :target="target" :model="model"
    :name-hint="form.nameWarning.value ?? undefined"
  >
    <div v-if="form.kind === 'ClusterRole'" class="flex items-center gap-3">
      <span class="text-sm font-medium">Rules</span>
      <ChoiceMenu v-model="variant" name="Rules" :options="ROLE_VARIANTS" />
    </div>

    <section v-if="variant === 'own'" class="flex flex-col gap-3" data-testid="role-rules">
      <h2 v-if="form.kind === 'Role'" class="text-sm font-medium">Rules</h2>
      <PathErrors :paths="[RULES_PATH]" />
      <PolicyRuleEditor v-for="rule in rules" :key="rule.key" :form="form" :index="rule.index" />
      <p v-if="rules.length === 0" class="text-xs text-muted-foreground">No rules: this role grants nothing.</p>
      <Button variant="outline" size="sm" class="self-start" data-testid="add-rule" @click="form.addRule">
        <Plus class="size-3.5" />
        Add rule
      </Button>
    </section>

    <section v-else class="flex flex-col gap-3" data-testid="role-aggregation">
      <p class="text-xs text-muted-foreground">
        Rules are filled from the ClusterRoles these select. Needs full cluster admin permissions to create.
      </p>
      <PathErrors :paths="[SELECTORS_PATH]" />
      <LabelSelectorEditor
        v-for="selector in selectors" :key="selector.key"
        :path="[...SELECTORS_PATH, selector.index]" :title="`Selector ${selector.index + 1}`"
        empty-text="Empty: every ClusterRole, cluster-admin included."
        :suggestions="form.labelSuggestions.value" value-title="ClusterRoles"
      >
        <template #actions>
          <Button variant="ghost" size="sm" :aria-label="`Remove selector ${selector.index + 1}`" @click="form.removeSelector(selector.index)">
            <X class="size-3.5" />
          </Button>
        </template>
      </LabelSelectorEditor>
      <Button variant="outline" size="sm" class="self-start" data-testid="add-selector" @click="form.addSelector">
        <Plus class="size-3.5" />
        Add selector
      </Button>
      <p v-if="form.selectsNow.value" class="text-xs text-muted-foreground" data-testid="selects-now">{{ form.selectsNow.value }}</p>
    </section>

    <section v-if="form.kind === 'ClusterRole'" class="flex flex-col gap-1.5" data-testid="grant-to">
      <span class="text-sm font-medium">Also grant to</span>
      <div class="flex gap-4">
        <label v-for="role in BUILT_IN_AGGREGATORS" :key="role" class="flex items-center gap-1.5 text-sm">
          <Checkbox
            :model-value="grantsTo(doc, role)" :data-testid="`grant-${role}`"
            @update:model-value="on => setGrantTo(doc, role, on === true)"
          />
          {{ role }}
        </label>
      </div>
      <p class="text-xs text-muted-foreground">
        Everyone bound to that built-in role gets these rules. view also flows into edit and admin.
      </p>
    </section>

    <template v-if="form.risks.value.length > 0" #risks>
      <RiskSummary :risks="form.risks.value" />
    </template>
  </CreatePageShell>
</template>
