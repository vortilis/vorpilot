<script setup lang="ts">
/**
 * PolicyRuleEditor — one rule of a Role or ClusterRole, as a card with its
 * summary line: about resources (API groups, resources, optional resource
 * names) or, in a ClusterRole, about non-resource URLs; and its verbs —
 * checkboxes of the standard ones with the Read, Edit and All presets, and
 * other verbs (escalate, bind, impersonate…) typed as chips into the same
 * list. Under it, what the rule grants in an unusual way, what will not work
 * as it reads, and its risks. State: useRoleForm, rules: roleKinds.ts.
 */
import { computed, inject } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import ChipListField from './ChipListField.vue'
import RuleSummary from './RuleSummary.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { fieldError } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import { URL_SUGGESTIONS, ruleOf } from '../../createForm/rbacRules'
import {
  RULE_KINDS, VERB_PRESETS, roleRuleRisks, ruleKindOf, ruleNotes, rulePath, toggleVerb, verbsOf, type RuleKind,
} from '../../createForm/roleKinds'
import type { RoleForm } from '../../composables/useRoleForm'

const props = defineProps<{
  form: RoleForm
  index: number
}>()

const { doc } = inject(FORM_DOC)!

const path = computed(() => rulePath(props.index))
const rule = computed(() => ruleOf(getAt(doc.object, path.value)))
const kind = computed<RuleKind>({
  get: () => ruleKindOf(doc, props.index),
  set: next => void props.form.chooseRuleKind(props.index, next),
})
const checkboxVerbs = computed(() => [...verbsOf(kind.value), '*'])
const isOther = (verb: string) => !checkboxVerbs.value.includes(verb)
const notes = computed(() => ruleNotes(rule.value, kind.value, props.form.kind, props.form.served))
const risks = computed(() => roleRuleRisks([rule.value], props.form.kind, props.form.served))
const verbsError = computed(() => fieldError(doc, [...path.value, 'verbs']))
const urlOptions = URL_SUGGESTIONS.map(value => ({ value }))
</script>

<template>
  <section class="flex flex-col gap-3 rounded-md border border-border p-3" data-testid="policy-rule">
    <div class="flex items-center justify-between gap-2">
      <div class="flex min-w-0 items-center gap-3">
        <span class="text-sm font-medium">Rule {{ index + 1 }}</span>
        <RuleSummary :rule="rule" :urls="kind === 'urls'" />
      </div>
      <Button variant="ghost" size="sm" :aria-label="`Remove rule ${index + 1}`" @click="form.removeRule(index)">
        <X class="size-3.5" />
      </Button>
    </div>
    <PathErrors :paths="[path]" />

    <div v-if="form.kind === 'ClusterRole'" class="flex items-center gap-2">
      <span class="text-sm">About</span>
      <ChoiceMenu v-model="kind" name="Rule kind" :options="RULE_KINDS" />
    </div>

    <template v-if="kind === 'resources'">
      <div class="grid grid-cols-2 items-start gap-4">
        <ChipListField
          :path="[...path, 'apiGroups']" label="API groups" :options="form.groupOptions.value" core required test-id="rule-groups"
        />
        <ChipListField
          :path="[...path, 'resources']" label="Resources" :options="form.resourceOptions(rule.apiGroups)" required
          test-id="rule-resources"
        />
      </div>
      <ChipListField
        :path="[...path, 'resourceNames']" label="Resource names" :options="[]" empty-text="Any object."
        test-id="rule-names"
      />
    </template>
    <ChipListField
      v-else
      :path="[...path, 'nonResourceURLs']" label="Non-resource URLs" :options="urlOptions" required
      hint="A path, or a prefix ending in * (/api/*); * alone is every path." test-id="rule-urls"
    />

    <div class="flex flex-col gap-1.5">
      <div class="flex items-center gap-3">
        <span class="text-sm font-medium">Verbs<span class="text-destructive"> *</span></span>
        <div v-if="kind === 'resources'" class="flex gap-1">
          <Button
            v-for="preset in VERB_PRESETS" :key="preset.value" variant="outline" size="sm" class="h-6 px-2 text-xs"
            :data-testid="`preset-${preset.value}`" @click="form.choosePreset(index, preset.value)"
          >
            {{ preset.label }}
          </Button>
        </div>
      </div>
      <div class="flex flex-wrap gap-x-4 gap-y-1.5">
        <label v-for="verb in checkboxVerbs" :key="verb" class="flex items-center gap-1.5 font-mono text-xs">
          <Checkbox
            :model-value="rule.verbs.includes(verb)" :data-testid="`verb-${verb}`"
            @update:model-value="on => toggleVerb(doc, index, verb, on === true)"
          />
          {{ verb }}
        </label>
      </div>
      <p v-if="verbsError" class="text-xs text-destructive" data-testid="verbs-error">{{ verbsError }}</p>
      <ChipListField
        v-if="kind === 'resources'"
        :path="[...path, 'verbs']" label="Other verbs" :options="form.otherVerbOptions" :only="isOther" hide-error
        empty-text="escalate, bind, impersonate…" test-id="rule-other-verbs"
      />
    </div>

    <ul v-if="notes.hints.length + notes.warnings.length + risks.length > 0" class="flex flex-col gap-0.5 text-xs">
      <li v-for="hint in notes.hints" :key="hint" class="text-muted-foreground" data-testid="rule-hint">{{ hint }}</li>
      <li v-for="warning in notes.warnings" :key="warning" class="text-status-warning" data-testid="rule-warning">{{ warning }}</li>
      <li
        v-for="risk in risks" :key="risk.text" :class="risk.severity <= 2 ? 'text-destructive' : 'text-status-warning'"
        data-testid="rule-risk"
      >
        {{ risk.text }}
      </li>
    </ul>
  </section>
</template>
