<script setup lang="ts">
/**
 * LimitRangeCreatePage — the create page of a LimitRange: a table per type
 * (LimitRangeTable; Container first, Pod and PVC added by a button, each at
 * most once), the example of what a container without resources gets once
 * the API fills the defaults, the warnings about containers and pods that
 * would be refused, and the other LimitRanges of the namespace. In the frame
 * every create page shares (CreatePageShell). State: useLimitRangeForm.
 */
import { Plus } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import CreatePageShell from './CreatePageShell.vue'
import LimitRangeTable from './LimitRangeTable.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { useContextStore } from '@/stores/contextStore'
import { useLimitRangeForm } from '../../composables/useLimitRangeForm'
import { pageModel } from '../../composables/useCreatePage'
import { LIMITS_PATH } from '../../createForm/limitRangeKinds'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useLimitRangeForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})

const model = pageModel(form)
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <p class="text-xs text-muted-foreground">
      Limits for each container, pod or PVC created in the namespace from now on. A container that sets no
      resources gets the defaults.
    </p>
    <PathErrors :paths="[LIMITS_PATH, ['spec']]" />
    <LimitRangeTable
      v-for="item in form.items.value" :key="`${item.index}-${item.type}`" :index="item.index" :type="item.type"
      @remove="form.removeType(item.index)"
    />
    <div class="flex gap-2">
      <Button
        v-for="spec in form.missingTypes.value" :key="spec.type" variant="outline" size="sm"
        :data-testid="`add-limit-${spec.type}`" @click="form.addType(spec.type)"
      >
        <Plus class="size-3.5" />
        {{ spec.type === 'PersistentVolumeClaim' ? 'PVC' : spec.type }} limits
      </Button>
    </div>

    <section class="flex flex-col gap-1" data-testid="limit-notes">
      <p v-if="form.example.value" class="text-xs text-muted-foreground" data-testid="limit-example">{{ form.example.value }}</p>
      <p v-for="warning in form.warnings.value" :key="warning" class="text-xs text-status-warning" data-testid="limit-warning">
        {{ warning }}
      </p>
      <p v-if="form.otherLimitRanges.value" class="text-xs text-muted-foreground">{{ form.otherLimitRanges.value }}</p>
    </section>
  </CreatePageShell>
</template>
