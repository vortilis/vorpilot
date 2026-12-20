<script setup lang="ts">
/**
 * PvcCreatePage — the create page of a PersistentVolumeClaim: a new volume
 * (made by the StorageClass, empty or from a source: a clone of a claim or a
 * restore of a snapshot) or an existing volume bound by name — one or the
 * other —, its size, access mode, volume mode and class, and Other fields for
 * the rest of the spec (selector, dataSourceRef, limits…), in the frame every
 * create page shares (CreatePageShell). What the objects it names say
 * (usePvcForm: a class that cannot clone, a volume that would not bind) shows
 * as warnings; they never stop a create. State: usePvcForm.
 */
import { computed } from 'vue'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import StorageClassChoice from './StorageClassChoice.vue'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { usePvcForm } from '../../composables/usePvcForm'
import { pageModel } from '../../composables/useCreatePage'
import { writeValue } from '../../createForm/formDoc'
import {
  ACCESS_MODES, CLASS_PATH, PVC_SPEC_OWNED, SIZE_PATH, SOURCE_PATH, VOLUME_MODES, VOLUME_PATH, accessModeOf, setSourceKind,
  type SourceKind, type VolumeChoice,
} from '../../createForm/pvcKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = usePvcForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})
const { doc, pickers } = form

const VOLUME_CHOICES: { value: VolumeChoice; label: string }[] = [
  { value: 'new', label: 'A new volume, made by the class' },
  { value: 'existing', label: 'An existing volume, bound by name' },
]
const volumeChoice = computed({
  get: () => form.volumeChoice.value,
  set: (next: VolumeChoice) => void form.chooseVolume(next),
})

const sources = computed<{ value: SourceKind; label: string }[]>(() => [
  { value: 'none', label: 'None: an empty volume' },
  { value: 'clone', label: 'A clone of a PVC' },
  ...(form.snapshotsServed || form.sourceKind.value === 'snapshot' ? [{ value: 'snapshot' as const, label: 'A restore of a snapshot' }] : []),
])
const sourceKind = computed({
  get: () => form.sourceKind.value,
  set: (next: SourceKind) => setSourceKind(doc, next),
})

const accessMode = computed({
  get: () => accessModeOf(doc.object, ['spec']),
  set: (mode: string) => writeValue(doc, ['spec', 'accessModes'], [mode]),
})

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <div class="flex flex-col gap-1.5">
      <span class="text-sm font-medium">Volume</span>
      <div class="w-80">
        <ChoiceMenu v-model="volumeChoice" name="Volume" wide :options="VOLUME_CHOICES" />
      </div>
    </div>

    <div class="grid grid-cols-3 items-start gap-4">
      <DocField :path="SIZE_PATH" label="Size" type="quantity" required placeholder="10Gi" mono />
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Access mode</span>
        <ChoiceMenu v-model="accessMode" wide name="Access mode" :options="ACCESS_MODES" />
        <PathErrors :paths="[['spec', 'accessModes']]" />
      </div>
      <DocField :path="['spec', 'volumeMode']" label="Volume mode" kind="choice" :options="VOLUME_MODES" />
    </div>

    <div class="grid grid-cols-2 items-start gap-4">
      <StorageClassChoice :path="CLASS_PATH" :classes="pickers.classes" :hint="form.classHint.value" />
    </div>

    <section v-if="form.volumeChoice.value === 'new'" class="flex flex-col gap-2" data-testid="pvc-source">
      <h2 class="text-sm font-medium">Source</h2>
      <div class="grid grid-cols-2 items-start gap-4">
        <ChoiceMenu v-model="sourceKind" name="Source" wide :options="sources" />
        <ObjectPicker
          v-if="sourceKind === 'clone'"
          :path="[...SOURCE_PATH, 'name']" label="PVC" :picker="pickers.claims" required
        />
        <ObjectPicker
          v-else-if="sourceKind === 'snapshot'"
          :path="[...SOURCE_PATH, 'name']" label="Snapshot" :picker="pickers.snapshots" required
        />
      </div>
      <PathErrors :paths="[SOURCE_PATH, [...SOURCE_PATH, 'kind'], [...SOURCE_PATH, 'apiGroup']]" />
      <p v-for="note in form.sourceNotes.value" :key="note" class="text-xs text-status-warning" data-testid="pvc-source-note">
        {{ note }}
      </p>
    </section>

    <section v-else class="flex flex-col gap-2" data-testid="pvc-volume">
      <div class="grid grid-cols-2 items-end gap-4">
        <ObjectPicker :path="VOLUME_PATH" label="PersistentVolume" :picker="pickers.volumes" required />
        <Button
          v-if="form.volume.value" variant="outline" size="sm" class="justify-self-start"
          data-testid="pvc-match-volume" @click="form.matchToVolume"
        >
          Match the volume
        </Button>
      </div>
      <p v-for="note in form.volumeNotes.value" :key="note" class="text-xs text-status-warning" data-testid="pvc-volume-note">
        {{ note }}
      </p>
    </section>

    <OtherFields :path="['spec']" :owned="PVC_SPEC_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </CreatePageShell>
</template>
