<template>
  <!--
    ResourceInfoBar - Compact inline resource info bar (no section-card border)

    Always rendered unconditionally for all resources. Shows created age, UID with copy,
    and owner reference chips with clickable router navigation.
    Format: Created 2h ago  ·  UID: a1b2c3d4...e5f6  [copy]  ·  Owner: [-> Kind/name] [ctrl]
  -->
  <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted-foreground font-mono py-1">
    <!-- Created age -->
    <span>Created {{ createdAgo }}</span>

    <!-- Separator + UID -->
    <span class="text-muted-foreground/40">&middot;</span>
    <span class="flex items-center gap-1">
      <span>UID:</span>
      <code class="text-foreground bg-muted px-1 py-0.5 rounded-xs">{{ truncatedUid }}</code>
      <Button variant="ghost" size="icon" class="size-5" title="Copy UID" @click="handleCopyUid">
        <Check v-if="isCopied('uid')" class="size-3 text-status-success" />
        <Copy v-else class="size-3" />
      </Button>
    </span>

    <!-- Owner refs (only if present) -->
    <template v-if="hasOwnerRefs">
      <span class="text-muted-foreground/40">&middot;</span>
      <span class="flex items-center gap-1 flex-wrap">
        <span>Owner:</span>
        <button
          v-for="owner in metadata.ownerReferences"
          :key="owner.uid"
          class="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-xs bg-muted hover:bg-accent text-foreground cursor-pointer border-none"
          @click="navigateToOwner(owner)"
        >
          <ArrowRight class="size-3 text-primary" />
          <span>{{ owner.kind }}/{{ owner.name }}</span>
          <span
            v-if="owner.controller"
            class="text-muted-foreground bg-background px-1 rounded-xs"
          >[ctrl]</span>
        </button>
      </span>
    </template>
  </div>
</template>

<script setup lang="ts">
/**
 * ResourceInfoBar - Compact inline resource info bar (no section-card border)
 *
 * Renders unconditionally for ALL resources (not through descriptor system).
 * Ports owner navigation and UID copy logic from the removed MetadataSection.
 */
import { computed } from 'vue'
import { Button } from '@/components/ui/button'
import { Copy, Check, ArrowRight } from 'lucide-vue-next'
import { useSectionCopy } from '@/composables/useSectionCopy'
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import { formatRelativeTime } from '@/utils/formatRelativeTime'
import type { ResourceMetadata, OwnerReference } from '@/composables/useResourceDetail'

const props = defineProps<{
  metadata: ResourceMetadata
  clusterId: string
}>()

const { navigateTo } = useResourceNavigation()
const { copyValue, isCopied } = useSectionCopy()

const createdAgo = computed(() =>
  props.metadata.creationTimestamp
    ? formatRelativeTime(props.metadata.creationTimestamp)
    : '\u2014'
)

const truncatedUid = computed(() => {
  const uid = props.metadata.uid
  if (uid.length <= 20) return uid
  return `${uid.slice(0, 8)}...${uid.slice(-8)}`
})

const hasOwnerRefs = computed(
  () => !!props.metadata.ownerReferences && props.metadata.ownerReferences.length > 0
)

async function handleCopyUid() {
  await copyValue('uid', props.metadata.uid)
}

function navigateToOwner(owner: OwnerReference) {
  navigateTo({
    kind: owner.kind,
    name: owner.name,
    namespace: props.metadata.namespace,
  })
}
</script>
