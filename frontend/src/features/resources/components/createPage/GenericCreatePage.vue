<script setup lang="ts">
/**
 * GenericCreatePage — the create page of every kind without a form of its
 * own (a Namespace, a ResourceQuota, a CRD's objects…): below the name,
 * namespace, labels and annotations of the frame, the fields drawn from the
 * cluster's schema from the root of the object, open at once — required ones
 * shown, the rest through "Add field" and "Add <item>". Required fields the
 * form cannot edit are listed as "Set in YAML", and Open in YAML becomes the
 * main button. Without a schema (an older hub, a failure) the frame's fields
 * remain. In the frame every create page shares (CreatePageShell). State:
 * useGenericForm.
 */
import { computed } from 'vue'
import { useContextStore } from '@/stores/contextStore'
import CreatePageShell from './CreatePageShell.vue'
import SchemaObjectEditor from '../createForm/SchemaObjectEditor.vue'
import { useGenericForm } from '../../composables/useGenericForm'
import { pageModel } from '../../composables/useCreatePage'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useGenericForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.target.namespaced ? props.startNamespace || context.namespace || '' : '',
})
const schema = form.schema

/** Required fields only YAML can set: Open in YAML leads, Create stays beside it. */
const yamlFirst = computed(() => form.yamlOnly.value.length > 0)

const model = pageModel(form, { bindFlow: form.bindFlow, afterCreate: form.afterCreate })
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model" :yaml-first="yamlFirst">
    <p v-if="!schema" class="rounded-sm bg-muted p-3 text-sm text-muted-foreground" data-testid="generic-schema-note">
      <template v-if="form.schemaLoading.value">Loading fields…</template>
      <template v-else>
        This form sets the name, labels and annotations. If {{ target.kind }} needs more, open it in YAML and add the rest.
      </template>
    </p>
    <p v-if="yamlFirst" class="rounded-sm bg-muted p-3 text-sm text-muted-foreground" data-testid="generic-yaml-only">
      Set in YAML: <span class="font-mono">{{ form.yamlOnly.value.join(', ') }}</span>
    </p>
    <SchemaObjectEditor v-if="schema" :node="schema.root" :path="[]" />
  </CreatePageShell>
</template>
