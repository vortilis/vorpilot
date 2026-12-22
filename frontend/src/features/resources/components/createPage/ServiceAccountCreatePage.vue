<script setup lang="ts">
/**
 * ServiceAccountCreatePage — the create page of a ServiceAccount: whether
 * pods mount its API token, its image pull Secrets (picked from the
 * namespace's registry Secrets, or typed), and the cloud identity its pods
 * take (an annotation, written through the Annotations rows). Other fields
 * hold the rest (the deprecated secrets list). In the frame every create page
 * shares (CreatePageShell). State: useServiceAccountForm.
 */
import { computed, useId } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useServiceAccountForm } from '../../composables/useServiceAccountForm'
import { pageModel } from '../../composables/useCreatePage'
import { keyedElements } from '../../createForm/itemIds'
import { getAt } from '../../createForm/objectPath'
import {
  AUTOMOUNT_CHOICES, AUTOMOUNT_PATH, CLOUD_CHOICES, PULL_SECRETS_PATH, SERVICE_ACCOUNT_OWNED, automountOf, identityOf,
  identityValue, setAutomount, setIdentityValue, type Automount, type Cloud,
} from '../../createForm/serviceAccountKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const clusters = useClustersStore()
const form = useServiceAccountForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
  clusterVersion: () => clusters.getCluster(props.clusterId)?.version,
})
const { doc } = form
const identityId = `sa-identity-${useId()}`

const automount = computed({
  get: () => automountOf(doc.object),
  set: (next: Automount) => setAutomount(doc, next),
})
const cloud = computed({
  get: () => form.cloud.value,
  set: (next: Cloud) => form.chooseCloud(next),
})
const identity = computed(() => identityOf(form.cloud.value))
const identityText = computed({
  get: () => identityValue(doc, form.cloud.value),
  set: (next: string | number) => setIdentityValue(doc, form.cloud.value, String(next).trim()),
})
const pullSecrets = computed(() => keyedElements(getAt(doc.object, PULL_SECRETS_PATH)))

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <div class="grid grid-cols-2 items-start gap-4">
      <div class="flex flex-col gap-1.5" data-testid="sa-automount">
        <span class="text-sm font-medium">Mount the API token in pods</span>
        <ChoiceMenu v-model="automount" wide name="Mount the API token" :options="AUTOMOUNT_CHOICES" />
        <PathErrors :paths="[AUTOMOUNT_PATH]" />
        <p class="text-xs text-muted-foreground">
          No is safer when the app does not call the Kubernetes API. A pod can still say otherwise.
        </p>
      </div>
    </div>

    <section class="flex flex-col gap-2" data-testid="sa-pull-secrets">
      <h2 class="text-sm font-medium">Image pull Secrets</h2>
      <p class="text-xs text-muted-foreground">Pods that use this ServiceAccount pull images with these registry credentials.</p>
      <PathErrors :paths="[PULL_SECRETS_PATH]" />
      <div v-for="entry in pullSecrets" :key="entry.key" class="flex items-end gap-2">
        <div class="w-80">
          <ObjectPicker :path="[...PULL_SECRETS_PATH, entry.index, 'name']" label="Secret" :picker="form.pullSecrets" required />
        </div>
        <Button variant="ghost" size="sm" :aria-label="`Remove pull Secret ${entry.index + 1}`" @click="form.removePullSecret(entry.index)">
          <X class="size-3.5" />
        </Button>
      </div>
      <Button variant="outline" size="sm" class="self-start" data-testid="add-pull-secret" @click="form.addPullSecret">
        <Plus class="size-3.5" />
        Add pull Secret
      </Button>
    </section>

    <section class="flex flex-col gap-2" data-testid="sa-identity">
      <h2 class="text-sm font-medium">Cloud identity</h2>
      <div class="grid grid-cols-2 items-start gap-4">
        <ChoiceMenu v-model="cloud" wide name="Cloud identity" :options="CLOUD_CHOICES" />
        <div v-if="identity" class="flex flex-col gap-1.5">
          <label :for="identityId" class="text-sm">{{ identity.field }}</label>
          <Input
            :id="identityId" v-model="identityText" class="font-mono" :placeholder="identity.placeholder"
            data-testid="sa-identity-value"
          />
        </div>
      </div>
      <p v-if="identity" class="text-xs text-muted-foreground">
        Written to the annotation <span class="font-mono">{{ identity.annotation }}</span>. {{ identity.hint }}
      </p>
    </section>

    <OtherFields :path="[]" :owned="SERVICE_ACCOUNT_OWNED" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </CreatePageShell>
</template>
