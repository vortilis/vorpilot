<script setup lang="ts">
/**
 * NetworkPolicyPeerEditor — one source (ingress) or destination (egress) of a
 * NetworkPolicy rule: pods of this namespace, namespaces, pods in namespaces
 * (both selectors in one peer: a pod must match both, not either), or an IP
 * block. Switching keeps the selector both variants have (networkPolicyKinds
 * setPeerKind). Pods can be filled from a workload: of this namespace with
 * the form's lists, or — in "pods in namespaces" — of the one namespace the
 * namespace selector names by name, with lists of that namespace
 * (NamedNamespaceFill, mounted only then: no fill when it names none or
 * several). An IP block says what it is for
 * and what a loosely typed one means.
 */
import { computed, inject } from 'vue'
import { X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import LabelSelectorEditor from './LabelSelectorEditor.vue'
import WorkloadFillButton from './WorkloadFillButton.vue'
import NamedNamespaceFill from './NamedNamespaceFill.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { getAt, type Path } from '../../createForm/objectPath'
import { namedNamespace } from '../../createForm/labelSelectors'
import { cidrHint } from '../../createForm/cidr'
import { PEER_KINDS, peerKindOf, setPeerKind, type PeerKind } from '../../createForm/networkPolicyKinds'
import type { NetworkPolicyForm } from '../../composables/useNetworkPolicyForm'

const props = defineProps<{
  form: NetworkPolicyForm
  clusterId: string
  /** The peer's path: spec.ingress[i].from[j]. */
  path: Path
  /** Namespace name label → names, suggested in namespace selectors. */
  namespaceSuggestions: Map<string, Map<string, number>>
}>()

const emit = defineEmits<{ remove: [] }>()

const { doc } = inject(FORM_DOC)!

const kind = computed({
  get: () => peerKindOf(getAt(doc.object, props.path)),
  set: (next: PeerKind) => setPeerKind(doc, props.path, next),
})

// "Pods in namespaces": pods of the one namespace named by name, from that namespace's lists (NamedNamespaceFill).
const named = computed(() => namedNamespace(getAt(doc.object, [...props.path, 'namespaceSelector'])) ?? '')

const blockHint = computed(() => {
  const cidr = getAt(doc.object, [...props.path, 'ipBlock', 'cidr'])
  return (typeof cidr === 'string' && cidrHint(cidr))
    || 'For addresses outside the cluster: pod addresses change, select pods by labels instead.'
})
const exceptHints = computed(() => {
  const except = getAt(doc.object, [...props.path, 'ipBlock', 'except'])
  return (Array.isArray(except) ? except : []).map(item => cidrHint(String(item))).filter((hint): hint is string => Boolean(hint))
})
</script>

<template>
  <div class="flex flex-col gap-3 rounded-md border border-border/70 p-3" data-testid="policy-peer">
    <div class="flex items-center justify-between gap-2">
      <ChoiceMenu v-model="kind" name="Peer" :options="PEER_KINDS" />
      <Button variant="ghost" size="icon" class="size-7" title="Remove" @click="emit('remove')">
        <X class="size-3.5" />
      </Button>
    </div>
    <PathErrors :paths="[path, [...path, 'ipBlock']]" />

    <template v-if="kind === 'pods'">
      <LabelSelectorEditor :path="[...path, 'podSelector']" title="Pods" empty-text="Empty: every pod in this namespace.">
        <template #actions>
          <WorkloadFillButton
            :lists="form.fill.lists" :namespace="form.namespace.value" :filling="form.fill.filling.value"
            :note="form.fill.noteFor([...path, 'podSelector'])" test-id="peer-fill"
            @fill="(source, name) => form.fillPeer(path, source, name)"
          />
        </template>
      </LabelSelectorEditor>
    </template>

    <template v-else-if="kind === 'namespaces'">
      <LabelSelectorEditor
        :path="[...path, 'namespaceSelector']" title="Namespaces" empty-text="Empty: every namespace."
        :suggestions="namespaceSuggestions" by-name
      />
    </template>

    <template v-else-if="kind === 'podsInNamespaces'">
      <p class="text-xs text-muted-foreground">Pods that match both: in one of these namespaces, and with these labels.</p>
      <LabelSelectorEditor
        :path="[...path, 'namespaceSelector']" title="Namespaces" empty-text="Empty: every namespace."
        :suggestions="namespaceSuggestions" by-name
      />
      <LabelSelectorEditor :path="[...path, 'podSelector']" title="Pods in them" empty-text="Empty: every pod in these namespaces.">
        <template v-if="named" #actions>
          <NamedNamespaceFill :cluster-id="clusterId" :namespace="named" :path="[...path, 'podSelector']" />
        </template>
      </LabelSelectorEditor>
    </template>

    <template v-else>
      <DocField
        :path="[...path, 'ipBlock', 'cidr']" label="CIDR" required mono placeholder="203.0.113.0/24" :hint="blockHint"
      />
      <DocField :path="[...path, 'ipBlock', 'except']" label="Except" kind="list" placeholder="203.0.113.8/29" />
      <p v-for="hint in exceptHints" :key="hint" class="text-xs text-muted-foreground">{{ hint }}</p>
    </template>
  </div>
</template>
