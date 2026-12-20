<script setup lang="ts">
/**
 * NamedNamespaceFill — "Fill from a workload" for the pods of a NetworkPolicy
 * peer that names one namespace by name ("pods in namespaces"): the lists and
 * the read are of that namespace, not the policy's, so they are made here.
 * Mounted only while one namespace is named, so a peer of another variant
 * holds no lists; a change of the named namespace reads that one.
 */
import { inject, toRef } from 'vue'
import WorkloadFillButton from './WorkloadFillButton.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { useSelectorFill, type FillSource } from '../../composables/useWorkloadFill'
import type { Path } from '../../createForm/objectPath'

const props = defineProps<{
  clusterId: string
  /** The namespace the peer names. */
  namespace: string
  /** The peer's pod selector. */
  path: Path
}>()

const { doc } = inject(FORM_DOC)!
const fill = useSelectorFill(props.clusterId, toRef(props, 'namespace'), doc, ['deployments', 'statefulsets', 'daemonsets'])

function onFill(source: FillSource, name: string): void {
  void fill.fillAt(props.path, source, name)
}
</script>

<template>
  <WorkloadFillButton
    :lists="fill.lists" :namespace="namespace" :filling="fill.filling.value" :note="fill.noteFor(path)"
    test-id="peer-fill" @fill="onFill"
  />
</template>
