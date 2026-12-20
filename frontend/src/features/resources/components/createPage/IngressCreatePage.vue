<script setup lang="ts">
/**
 * IngressCreatePage — the create page of an Ingress: its class (the
 * cluster's default marked; without one, an Ingress with no class is served
 * by few controllers), the rules (hosts, paths, backends), an optional
 * default backend and TLS — in the frame every create page shares
 * (CreatePageShell). State: useIngressForm, created here so the frame's
 * fields and the sections edit one object.
 */
import { computed } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import CreatePageShell from './CreatePageShell.vue'
import IngressBackendEditor from './IngressBackendEditor.vue'
import IngressRulesEditor from './IngressRulesEditor.vue'
import IngressTlsEditor from './IngressTlsEditor.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore } from '@/stores/contextStore'
import { useIngressForm } from '../../composables/useIngressForm'
import { PICKERS, usePickerList } from '../../composables/usePickerList'
import { pageModel } from '../../composables/useCreatePage'
import { removeField, writeValue } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const clusters = useClustersStore()
const context = useContextStore()
const form = useIngressForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc } = form

const pickers = {
  classes: usePickerList(props.clusterId, form.namespace, PICKERS.ingressClasses),
  services: usePickerList(props.clusterId, form.namespace, PICKERS.backendServices),
  tlsSecrets: usePickerList(props.clusterId, form.namespace, PICKERS.tlsSecrets),
}

/** The class hint: who serves an Ingress without a class, once the list is known. */
const classHint = computed(() => {
  const classes = pickers.classes
  if (getAt(doc.object, ['spec', 'ingressClassName'])) return undefined
  if (classes.status.value !== 'ready') return 'Empty: the cluster\'s default class, if it has one.'
  const fallback = classes.names.value.find(name => classes.notes.value[name] === 'default')
  return fallback
    ? `Empty: the cluster's default class (${fallback}).`
    : 'The cluster has no default class: with none picked, most controllers will not serve this Ingress.'
})

const hasDefaultBackend = computed(() => getAt(doc.object, ['spec', 'defaultBackend']) !== undefined)

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <div class="max-w-md">
      <ObjectPicker :path="['spec', 'ingressClassName']" label="Ingress class" :picker="pickers.classes" :hint="classHint" />
    </div>

    <IngressRulesEditor :services="pickers.services" :port-reads="form.servicePortReads" />

    <section class="flex flex-col gap-3">
      <div class="flex items-center justify-between">
        <h2 class="text-sm font-medium">Default backend</h2>
        <Button
          v-if="hasDefaultBackend" variant="ghost" size="sm" class="gap-1" aria-label="Remove the default backend"
          @click="removeField(doc, ['spec', 'defaultBackend'])"
        >
          <X class="size-3.5" />
          Remove
        </Button>
      </div>
      <IngressBackendEditor
        v-if="hasDefaultBackend"
        :path="['spec', 'defaultBackend']" :services="pickers.services" :port-reads="form.servicePortReads"
      />
      <div v-else>
        <Button variant="outline" size="sm" class="gap-1" @click="writeValue(doc, ['spec', 'defaultBackend'], { service: {} })">
          <Plus class="size-3.5" />
          Add default backend
        </Button>
        <p class="mt-1 text-xs text-muted-foreground">Serves requests no rule matches.</p>
      </div>
    </section>

    <IngressTlsEditor :secrets="pickers.tlsSecrets" />
  </CreatePageShell>
</template>
