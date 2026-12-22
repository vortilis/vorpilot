<script setup lang="ts">
/**
 * NamespaceCreatePage — the create page of a Namespace: Pod Security levels
 * (PodSecurityEditor, labels), and the boxes that make NetworkPolicies in it
 * once it exists — deny incoming traffic, and under it allow traffic between
 * its pods. A denial to create those policies blocks Create, said at the box,
 * and so is why Open in YAML did not open (no valid name). The boxes are
 * locked while a create runs.
 * Other fields hold the rest of the spec (finalizers). In the frame every
 * create page shares (CreatePageShell). State: useNamespaceForm.
 */
import { Checkbox } from '@/components/ui/checkbox'
import CreatePageShell from './CreatePageShell.vue'
import PodSecurityEditor from './PodSecurityEditor.vue'
import OtherFields from '../createWorkload/OtherFields.vue'
import { useNamespaceForm } from '../../composables/useNamespaceForm'
import { pageModel } from '../../composables/useCreatePage'
import { ALLOW_POLICY, DENY_POLICY } from '../../createForm/namespaceKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

// A Namespace has no namespace: the address's ?ns= is not its own.
const form = useNamespaceForm({ clusterId: props.clusterId, target: props.target, namespace: '' })
const { choice } = form

const model = pageModel(form, {
  dirty: form.dirty,
  onIdentityChange: form.onIdentityChange,
  dependents: form.dependents,
  blocked: () => form.blockedReason.value,
  confirmOpenInYaml: form.confirmOpenInYaml,
  bindFlow: form.bindFlow,
})
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <PodSecurityEditor />

    <section class="flex flex-col gap-2" data-testid="namespace-policies">
      <h2 class="text-sm font-medium">Network</h2>
      <label class="flex items-center gap-2 text-sm">
        <Checkbox
          :model-value="choice.deny" :disabled="form.locked.value" data-testid="deny-ingress"
          @update:model-value="on => form.setDeny(on === true)"
        />
        Deny incoming traffic to pods by default
      </label>
      <p class="text-xs text-muted-foreground">
        Creates the NetworkPolicy <span class="font-mono">{{ DENY_POLICY }}</span> after the namespace. Works only if the
        cluster's network plugin enforces NetworkPolicies. Ingress controllers, monitoring and webhooks are blocked too
        until a policy lets them in.
      </p>
      <p v-if="form.blockedReason.value" class="text-xs text-destructive" data-testid="deny-ingress-blocked">
        {{ form.blockedReason.value }}
      </p>
      <p v-if="form.yamlRefusal.value" class="text-xs text-destructive" data-testid="deny-ingress-yaml">
        {{ form.yamlRefusal.value }}
      </p>
      <div v-if="choice.deny" class="ml-6 flex flex-col gap-1">
        <label class="flex items-center gap-2 text-sm">
          <Checkbox
            :model-value="choice.allowSameNamespace" :disabled="form.locked.value" data-testid="allow-same-namespace"
            @update:model-value="on => (choice.allowSameNamespace = on === true)"
          />
          Allow traffic between pods of this namespace
        </label>
        <p class="text-xs text-muted-foreground">
          Adds <span class="font-mono">{{ ALLOW_POLICY }}</span>. Without it the namespace's pods can't reach each
          other. Traffic from other namespaces stays blocked.
        </p>
      </div>
    </section>

    <OtherFields :path="['spec']" :owned="{}" :schema="form.schema.value" :loading="form.schemaLoading.value" />
  </CreatePageShell>
</template>
