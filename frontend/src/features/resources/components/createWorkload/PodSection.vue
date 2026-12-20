<script setup lang="ts">
/**
 * PodSection — the Pod tab of the create page: what applies to the whole pod
 * — restart policy (where the kind takes more than one), the ServiceAccount,
 * the Secrets to pull images with (registry credentials only), how long a
 * stopping pod gets, the volumes, scheduling, the pod's security, and the pod
 * spec's Other fields (DNS, host namespaces, topology spread…).
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from './ObjectPicker.vue'
import OtherFields from './OtherFields.vue'
import PathErrors from './PathErrors.vue'
import SchedulingSection from './SchedulingSection.vue'
import SecurityEditor from './SecurityEditor.vue'
import VolumesEditor from './VolumesEditor.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { itemId } from '../../createForm/itemIds'
import { getAt } from '../../createForm/objectPath'
import { volumesPath, type WorkloadKind } from '../../createForm/workloadKinds'
import { POD_SPEC_OWNED } from '../../createForm/workloadOwnership'
import type { NodeInfo } from '../../affinity/nodeScheduling'
import type { NodesState } from '../../affinity/useAffinityNodes'
import type { WorkloadForm } from '../../composables/useWorkloadForm'
import type { PickerList } from '../../composables/usePickerList'
import type { ObjectKeys } from '../../composables/useObjectKeys'

const props = defineProps<{
  kind: WorkloadKind
  form: WorkloadForm
  serviceAccounts: PickerList
  secrets: PickerList
  pullSecrets: PickerList
  configMaps: PickerList
  pvcs: PickerList
  priorityClasses: PickerList
  keys: ObjectKeys
  nodes: readonly NodeInfo[]
  nodesState: NodesState
}>()

const { doc } = inject(FORM_DOC)!
const pod = computed(() => props.kind.podSpec)
const pullSecretsPath = computed(() => [...pod.value, 'imagePullSecrets'])
const pullSecretEntries = computed(() => {
  const list = getAt(doc.object, pullSecretsPath.value)
  return Array.isArray(list) ? (list as object[]) : []
})

const restartOptions = computed(() => props.kind.restartPolicies.map(value => ({ value, label: value })))
</script>

<template>
  <div class="flex flex-col gap-5">
    <div class="grid grid-cols-2 gap-4">
      <DocField
        v-if="kind.restartPolicies.length > 1"
        :path="[...pod, 'restartPolicy']" label="Restart policy" kind="choice" :options="restartOptions"
      />
      <ObjectPicker
        :path="[...pod, 'serviceAccountName']" label="ServiceAccount" :picker="serviceAccounts"
        hint="Empty: the namespace's default"
      />
      <DocField
        :path="[...pod, 'terminationGracePeriodSeconds']" label="Stop grace period (seconds)" type="integer"
        :rules="{ min: 0 }" placeholder="30"
      />
    </div>

    <div class="flex flex-col gap-2">
      <div class="text-sm font-medium">Image pull Secrets</div>
      <PathErrors :paths="[pullSecretsPath, ...pullSecretEntries.map((_, index) => [...pullSecretsPath, index])]" />
      <div v-for="(entry, index) in pullSecretEntries" :key="itemId(entry)" class="flex items-start gap-2">
        <div class="flex-1">
          <ObjectPicker
            :path="[...pullSecretsPath, index, 'name']" :label="`Secret ${index + 1}`" :picker="pullSecrets" required
            hint="Registry credentials (dockerconfigjson)"
          />
        </div>
        <Button
          variant="ghost" size="icon" class="mt-6 shrink-0" :title="`Remove pull Secret ${index + 1}`"
          @click="removeElement(doc, pullSecretsPath, index)"
        >
          <X class="size-4" />
        </Button>
      </div>
      <Button variant="outline" size="sm" class="self-start" @click="addElement(doc, pullSecretsPath, {})">
        <Plus class="size-3.5" />
        Add pull Secret
      </Button>
    </div>

    <VolumesEditor
      :path="volumesPath(kind)" :schema="form.schema.value" :schema-loading="form.schemaLoading.value"
      :config-maps="configMaps" :secrets="secrets" :pvcs="pvcs" :keys="keys"
    />

    <SchedulingSection :kind="kind" :form="form" :nodes="nodes" :nodes-state="nodesState" :priority-classes="priorityClasses" />

    <div class="flex flex-col gap-2">
      <div class="text-sm font-medium">Security</div>
      <SecurityEditor :path="[...pod, 'securityContext']" scope="pod" />
    </div>

    <OtherFields :path="pod" :owned="POD_SPEC_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </div>
</template>
