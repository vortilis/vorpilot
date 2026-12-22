<script setup lang="ts">
/**
 * CreatePageShell — the frame of every create page: the title, the object's
 * name, namespace, labels and annotations on top, the kind's form in the
 * default slot, the preview in its place, the errors no field holds, the
 * kind's summary of what is risky above the buttons (the risks slot) and next
 * to it the API server's warnings of a dry-run that stopped the create (the
 * button then reads Create anyway: useCreateFlow), and
 * Open in YAML, Cancel, Preview and Create at the bottom (Open in YAML is
 * the main button when the form cannot set what the kind requires:
 * yamlFirst). Behaviour: useCreatePage. The kind's page creates its form (and
 * provides it to the fields, FORM_DOC) before mounting this, so the fields
 * here edit the same object as the slot's.
 */
import { Button } from '@/components/ui/button'
import { KeyboardHint } from '@/components/ui/kbd'
import SearchSelect from '@/components/SearchSelect.vue'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { fieldError } from '../../createForm/formDoc'
import { apiVersionOf, type CreateTarget } from '../../createForm/createTargets'
import { useCreatePage, type CreatePageModel } from '../../composables/useCreatePage'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  model: CreatePageModel
  /** A hint under the name field. */
  nameHint?: string
  /** Open in YAML leads: required fields only YAML can set. */
  yamlFirst?: boolean
}>()

const page = useCreatePage({ clusterId: props.clusterId, target: props.target, model: props.model })
const { flow, namespaceModel, namespaceOptions, showPreview, preview, generalErrors, togglePreview, cancel } = page
const doc = props.model.doc
</script>

<template>
  <div class="flex h-full flex-col">
    <header class="flex items-baseline gap-3 border-b border-border px-6 py-4">
      <h1 class="text-lg font-medium">Create {{ target.kind }}</h1>
      <span class="font-mono text-xs text-muted-foreground">{{ apiVersionOf(target) }}</span>
    </header>

    <div class="flex-1 overflow-y-auto px-6 py-4">
      <div class="mx-auto flex max-w-5xl flex-col gap-5">
        <p v-if="flow.deniedHint.value" class="rounded-sm border border-destructive/40 p-3 text-sm text-destructive">
          {{ flow.deniedHint.value }}
        </p>

        <PathErrors :paths="[['metadata']]" />
        <div class="grid grid-cols-2 gap-4">
          <DocField :path="['metadata', 'name']" label="Name" required mono :hint="nameHint" placeholder="my-app" />
          <div v-if="target.namespaced" class="flex flex-col gap-1.5">
            <span class="text-sm font-medium">Namespace<span class="text-destructive"> *</span></span>
            <SearchSelect
              v-model="namespaceModel"
              :options="namespaceOptions"
              allow-typed
              placeholder="Choose a namespace…"
              data-testid="create-namespace"
            />
            <p v-if="fieldError(doc, ['metadata', 'namespace'])" class="text-xs text-destructive">
              {{ fieldError(doc, ['metadata', 'namespace']) }}
            </p>
          </div>
          <DocField :path="['metadata', 'labels']" label="Labels" kind="map" key-placeholder="app.kubernetes.io/name" />
          <DocField :path="['metadata', 'annotations']" label="Annotations" kind="map" multiline-values />
        </div>

        <pre v-if="showPreview" class="overflow-auto rounded-md bg-muted p-3 font-mono text-xs" data-testid="create-preview">{{ preview }}</pre>
        <slot v-else />

        <!-- pre-line: a refusal may be several lines (an RBAC escalation lists what is missing). -->
        <ul v-if="generalErrors.length > 0" class="flex flex-col gap-1 text-sm text-destructive" data-testid="create-errors">
          <li v-for="(message, index) in generalErrors" :key="index" class="whitespace-pre-line">{{ message }}</li>
        </ul>
      </div>
    </div>

    <div v-if="$slots.risks || flow.clusterWarnings.value.length > 0" class="border-t border-border px-6 py-2">
      <div class="mx-auto flex max-w-5xl flex-col gap-2">
        <slot name="risks" />
        <!-- The API server's text: interpolated only, scrolled past a height -->
        <div
          v-if="flow.clusterWarnings.value.length > 0"
          class="max-h-40 overflow-y-auto rounded-sm border border-status-warning/40 px-3 py-2 text-sm"
          data-testid="create-cluster-warnings"
        >
          <p class="text-xs font-medium text-status-warning">The cluster warns about this object</p>
          <ul class="mt-1 flex flex-col gap-1">
            <li v-for="(line, index) in flow.clusterWarnings.value" :key="index" class="whitespace-pre-wrap break-words">{{ line }}</li>
          </ul>
        </div>
      </div>
    </div>

    <footer class="flex items-center justify-between gap-2 border-t border-border px-6 py-3">
      <Button
        :variant="yamlFirst ? 'default' : 'outline'" :disabled="flow.busy.value || flow.opening.value" data-testid="create-open-yaml"
        @click="flow.openInYaml"
      >
        Open in YAML
      </Button>
      <div class="flex gap-2">
        <Button variant="outline" @click="cancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button variant="outline" :disabled="flow.busy.value" @click="togglePreview">
          {{ showPreview ? 'Back to form' : 'Preview' }}
        </Button>
        <Button
          :variant="yamlFirst ? 'outline' : 'default'" :disabled="!flow.canCreate.value" data-testid="create-submit"
          @click="flow.create"
        >
          {{ flow.busy.value ? 'Creating…' : flow.acknowledged.value ? 'Create anyway' : 'Create' }}
          <KeyboardHint>⌘↵</KeyboardHint>
        </Button>
      </div>
    </footer>
  </div>
</template>
