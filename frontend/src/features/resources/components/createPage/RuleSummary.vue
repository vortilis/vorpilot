<script setup lang="ts">
/**
 * RuleSummary — one RBAC rule as a line ("get, list, watch on pods, services
 * (core)"), as rbacRules.ruleSummary reads it: on a rule's card while it is
 * edited, and wherever a role's rules are shown.
 */
import { computed } from 'vue'
import { isUrlRule, ruleSummary, type PolicyRule } from '../../createForm/rbacRules'

const props = defineProps<{
  rule: PolicyRule
  /** The rule is about non-resource URLs, even with none yet. */
  urls?: boolean
}>()

// An absent boolean prop is false, not undefined: the rule's own URLs still count.
const text = computed(() => ruleSummary(props.rule, props.urls || isUrlRule(props.rule)))
</script>

<template>
  <span class="font-mono text-xs text-muted-foreground" data-testid="rule-summary">{{ text }}</span>
</template>
