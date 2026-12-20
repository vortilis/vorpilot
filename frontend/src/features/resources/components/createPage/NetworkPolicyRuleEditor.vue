<script setup lang="ts">
/**
 * NetworkPolicyRuleEditor — one rule of a NetworkPolicy, ingress or egress:
 * its sources or destinations (NetworkPolicyPeerEditor; none means anywhere,
 * said so) and its ports (none means all ports; a row without a number, all
 * ports of its protocol). A range's end (endPort) is offered where the
 * cluster takes it, after a port number. In an ingress rule the ports of the
 * workload the policy was filled from are suggested: in egress a port is the
 * destination's.
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import SuggestMenu from '../../affinity/SuggestMenu.vue'
import NetworkPolicyPeerEditor from './NetworkPolicyPeerEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { getAt, type Path } from '../../createForm/objectPath'
import { fieldError, removeElement, writeValue } from '../../createForm/formDoc'
import { keyedElements } from '../../createForm/itemIds'
import {
  PROTOCOLS, addPeer, addPort, peersKey, removeRule, rulesPath, type Direction,
} from '../../createForm/networkPolicyKinds'
import type { NetworkPolicyForm } from '../../composables/useNetworkPolicyForm'

const props = defineProps<{
  form: NetworkPolicyForm
  clusterId: string
  direction: Direction
  index: number
  namespaceSuggestions: Map<string, Map<string, number>>
}>()

const { doc } = inject(FORM_DOC)!

const rule = computed<Path>(() => [...rulesPath(props.direction), props.index])
const peersPath = computed<Path>(() => [...rule.value, peersKey(props.direction)])
const ingress = computed(() => props.direction === 'Ingress')

const peers = computed(() => keyedElements(getAt(doc.object, peersPath.value)))
const ports = computed(() => keyedElements(getAt(doc.object, [...rule.value, 'ports'])))

const portAt = (k: number) => (getAt(doc.object, [...rule.value, 'ports', k]) ?? {}) as Record<string, unknown>
const showsEnd = (k: number) => {
  const port = portAt(k)
  return port.endPort !== undefined || (props.form.endPortOffered.value && typeof port.port === 'number')
}
const anyEnd = computed(() => ports.value.some(({ index }) => showsEnd(index)))
/** "No port" only when none was typed: a number out of range is not in the object, and its field says why. */
const noPort = (k: number) => portAt(k).port === undefined && !fieldError(doc, [...rule.value, 'ports', k, 'port'])

const portSuggestions = computed(() => (ingress.value ? props.form.filled.value?.ports ?? [] : []).map(port => ({
  value: `${port.port}/${port.protocol}`,
  label: port.name ? `${port.port}/${port.protocol} (${port.name})` : `${port.port}/${port.protocol}`,
})))

function pickPort(k: number, value: string): void {
  const [port, protocol] = value.split('/')
  writeValue(doc, [...rule.value, 'ports', k, 'port'], Number(port))
  writeValue(doc, [...rule.value, 'ports', k, 'protocol'], protocol)
}

const anywhere = computed(() => (ingress.value ? 'From anywhere.' : 'To anywhere.'))
</script>

<template>
  <div class="flex flex-col gap-3 rounded-md border border-border p-3" data-testid="policy-rule">
    <div class="flex items-center justify-between gap-2">
      <h3 class="text-sm font-medium">Rule {{ index + 1 }}</h3>
      <Button variant="ghost" size="icon" class="size-7" title="Remove the rule" @click="removeRule(doc, direction, index)">
        <X class="size-3.5" />
      </Button>
    </div>
    <PathErrors :paths="[rule]" />

    <div class="flex flex-col gap-2">
      <span class="text-sm font-medium">{{ ingress ? 'From' : 'To' }}</span>
      <NetworkPolicyPeerEditor
        v-for="peer in peers" :key="peer.key"
        :form="form" :cluster-id="clusterId" :path="[...peersPath, peer.index]" :namespace-suggestions="namespaceSuggestions"
        @remove="removeElement(doc, peersPath, peer.index)"
      />
      <p v-if="peers.length === 0" class="text-xs text-muted-foreground" data-testid="policy-anywhere">{{ anywhere }}</p>
      <PathErrors :paths="[peersPath]" />
      <Button variant="outline" size="sm" class="self-start" @click="addPeer(doc, rule, direction)">
        <Plus class="size-3.5" />
        {{ ingress ? 'Add a source' : 'Add a destination' }}
      </Button>
    </div>

    <div class="flex flex-col gap-2">
      <span class="text-sm font-medium">Ports</span>
      <div v-for="{ key, index: k } in ports" :key="key" class="flex flex-col gap-1" data-testid="policy-port">
        <div class="grid grid-cols-[8rem_1fr_1fr_auto] items-end gap-2">
          <DocField :path="[...rule, 'ports', k, 'protocol']" label="Protocol" kind="choice" :options="PROTOCOLS" />
          <div class="flex items-end gap-1">
            <div class="min-w-0 flex-1">
              <DocField
                :path="[...rule, 'ports', k, 'port']" label="Port" type="intOrString" :rules="{ min: 1, max: 65535 }"
                mono placeholder="all"
              />
            </div>
            <SuggestMenu
              :items="portSuggestions" title="Ports of the workload's pods" @pick="value => pickPort(k, value)"
            />
          </div>
          <DocField
            v-if="showsEnd(k)"
            :path="[...rule, 'ports', k, 'endPort']" label="To port" type="integer" :rules="{ min: 1, max: 65535 }"
            mono placeholder="none"
          />
          <span v-else />
          <Button
            variant="ghost" size="icon" class="size-9" title="Remove the port"
            @click="removeElement(doc, [...rule, 'ports'], k)"
          >
            <X class="size-3.5" />
          </Button>
        </div>
        <PathErrors :paths="[[...rule, 'ports', k]]" />
        <p v-if="noPort(k)" class="text-xs text-muted-foreground">
          No port: every {{ portAt(k).protocol ?? 'TCP' }} port.
        </p>
      </div>
      <p v-if="ports.length === 0" class="text-xs text-muted-foreground">All ports.</p>
      <p v-if="anyEnd" class="text-xs text-muted-foreground">A network plugin without port ranges applies only the first port.</p>
      <PathErrors :paths="[[...rule, 'ports']]" />
      <Button variant="outline" size="sm" class="self-start" @click="addPort(doc, rule)">
        <Plus class="size-3.5" />
        Add a port
      </Button>
    </div>
  </div>
</template>
