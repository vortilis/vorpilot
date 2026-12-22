<script setup lang="ts">
/**
 * StorageClassCreatePage — the create page of a StorageClass: the
 * provisioner (the cluster's CSI drivers, the provisioners its classes use,
 * no-provisioner, or typed), its parameters with "Copy from a class" of the
 * same provisioner, the reclaim policy, when volumes are made (starting at
 * "when a pod uses the PVC"), volume expansion, mount options and the
 * default-class switch, warned about when another class is default. Other
 * fields hold allowedTopologies. In the frame every create page shares
 * (CreatePageShell). State: useStorageClassForm.
 */
import { computed } from 'vue'
import { ChevronDown } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '@/components/ui/dropdown-menu'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import SearchSelect from '@/components/SearchSelect.vue'
import CreatePageShell from './CreatePageShell.vue'
import DocField from '../createForm/DocField.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useStorageClassForm } from '../../composables/useStorageClassForm'
import { pageModel } from '../../composables/useCreatePage'
import { fieldError, writeValue } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import {
  BINDING_CHOICES, BINDING_HINTS, BINDING_PATH, EXPANSION_PATH, MOUNT_OPTIONS_PATH, PARAMETERS_PATH, PROVISIONER_PATH,
  RECLAIM_CHOICES, RECLAIM_HINTS, RECLAIM_PATH, STORAGE_CLASS_OWNED, bindingOf, isDefaultClass, reclaimOf, setDefaultClass,
} from '../../createForm/storageClassKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

// A StorageClass has no namespace: the address's ?ns= is not its own.
const form = useStorageClassForm({ clusterId: props.clusterId, target: props.target, namespace: '' })
const { doc } = form

const provisioner = computed({
  get: () => String(getAt(doc.object, PROVISIONER_PATH) ?? ''),
  set: (next: string) => writeValue(doc, PROVISIONER_PATH, next.trim() || undefined),
})
const reclaim = computed({
  get: () => reclaimOf(doc.object),
  set: (next: string) => writeValue(doc, RECLAIM_PATH, next),
})
const binding = computed({
  get: () => bindingOf(doc.object),
  set: (next: string) => writeValue(doc, BINDING_PATH, next),
})
const expansion = computed(() => getAt(doc.object, EXPANSION_PATH) === true)
const isDefault = computed(() => isDefaultClass(doc.object))

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <p class="text-xs text-muted-foreground">
      After the class is created, its provisioner, parameters, reclaim policy and binding mode can't be changed.
    </p>

    <div class="grid grid-cols-2 items-start gap-4">
      <div class="flex flex-col gap-1.5" data-testid="sc-provisioner">
        <span class="text-sm font-medium">Provisioner<span class="text-destructive"> *</span></span>
        <SearchSelect
          v-model="provisioner" :options="form.provisionerOptions.value" allow-typed
          placeholder="Choose a provisioner…" data-testid="sc-provisioner-select"
        />
        <p v-if="fieldError(doc, PROVISIONER_PATH)" class="text-xs text-destructive">{{ fieldError(doc, PROVISIONER_PATH) }}</p>
        <p class="text-xs text-muted-foreground">The driver that makes the volumes. Its parameters are its own.</p>
      </div>
    </div>

    <section class="flex flex-col gap-2" data-testid="sc-parameters">
      <DocField :path="PARAMETERS_PATH" label="Parameters" kind="map" key-placeholder="type" />
      <DropdownMenu v-if="form.sources.value.length > 0">
        <DropdownMenuTrigger as-child>
          <Button variant="outline" size="sm" class="self-start" data-testid="sc-copy">
            Copy from a class
            <ChevronDown class="size-3" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem v-for="name in form.sources.value" :key="name" :data-copy="name" @select="form.copyFrom(name)">
            {{ name }}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </section>

    <div class="grid grid-cols-2 items-start gap-4">
      <div class="flex flex-col gap-1.5" data-testid="sc-reclaim">
        <span class="text-sm font-medium">Reclaim policy</span>
        <ChoiceMenu v-model="reclaim" wide name="Reclaim policy" :options="RECLAIM_CHOICES" />
        <PathErrors :paths="[RECLAIM_PATH]" />
        <p class="text-xs text-muted-foreground">{{ RECLAIM_HINTS[reclaim] }}</p>
      </div>
      <div class="flex flex-col gap-1.5" data-testid="sc-binding">
        <span class="text-sm font-medium">Make the volume</span>
        <ChoiceMenu v-model="binding" wide name="Make the volume" :options="BINDING_CHOICES" />
        <PathErrors :paths="[BINDING_PATH]" />
        <p class="text-xs text-muted-foreground">{{ BINDING_HINTS[binding] }}</p>
      </div>
    </div>

    <div class="flex flex-col gap-1">
      <label class="flex items-center gap-2 text-sm">
        <Checkbox
          :model-value="expansion" data-testid="sc-expansion"
          @update:model-value="on => writeValue(doc, EXPANSION_PATH, on === true ? true : undefined)"
        />
        Allow volume expansion
      </label>
      <p class="text-xs text-muted-foreground">A PVC may then ask for more space. Works only if the driver can grow volumes.</p>
    </div>

    <DocField :path="MOUNT_OPTIONS_PATH" label="Mount options" kind="list" placeholder="debug" />

    <section class="flex flex-col gap-1" data-testid="sc-default">
      <label class="flex items-center gap-2 text-sm">
        <Checkbox :model-value="isDefault" data-testid="sc-default-switch" @update:model-value="on => setDefaultClass(doc, on === true)" />
        Default class
      </label>
      <p class="text-xs text-muted-foreground">
        PVCs without a class get this one, including those waiting now.
      </p>
      <p
        v-if="form.defaultNote.value" class="text-xs" :class="isDefault ? 'text-status-warning' : 'text-muted-foreground'"
        data-testid="sc-default-note"
      >
        {{ form.defaultNote.value }}
      </p>
    </section>

    <OtherFields :path="[]" :owned="STORAGE_CLASS_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </CreatePageShell>
</template>
