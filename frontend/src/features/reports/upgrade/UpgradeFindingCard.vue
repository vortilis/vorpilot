<!--
  UpgradeFindingCard — one finding of the upgrade check. Folded, it is one
  line: severity, title and how many objects it names; open, it adds the
  detail, the action and when it is due, what was seen (evidence), and the
  objects (links to their pages when the cluster serves the kind, a Helm
  release's to the release's page; the first
  few shown, the rest behind a toggle, and a count past what Scout listed).
  The section above it owns whether it is open (UpgradeFindingSection).
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ChevronRight, CircleAlert, Info, OctagonX } from 'lucide-vue-next'
import { useResourceNavigation } from '@/composables/useResourceNavigation'
import type { UpgradeFinding, UpgradeObject } from '@/services/adapters/types-upgrade'
import { SEVERITY_LABELS, TIMING_LABELS } from './upgradeView'

const props = defineProps<{ finding: UpgradeFinding; open: boolean }>()
defineEmits<{ toggle: [] }>()

const SHOWN = 5
// A Helm release is no Kubernetes resource: its link is the release's page.
const HELM_RELEASE = 'helm-release'
const expanded = ref(false)
const { navigateToByKindKey } = useResourceNavigation()
const route = useRoute()
const router = useRouter()

const icon = computed(() => ({ blocker: OctagonX, warning: CircleAlert, info: Info })[props.finding.severity])
const tone = computed(() => ({
  blocker: 'text-status-error', warning: 'text-status-warning', info: 'text-status-info',
})[props.finding.severity])
const severityLabel = computed(() => SEVERITY_LABELS[props.finding.severity])

// A Helm release named first is where the finding is fixed, not one of the
// objects it counts.
const objectCount = computed(() =>
  props.finding.objects.filter(o => o.resourceType !== HELM_RELEASE).length + props.finding.moreObjects)
const objects = computed(() => (expanded.value ? props.finding.objects : props.finding.objects.slice(0, SHOWN)))
const hidden = computed(() => props.finding.objects.length - objects.value.length)

function goTo(object: UpgradeObject) {
  if (object.resourceType === HELM_RELEASE) {
    void router.push({
      name: 'helm-release',
      params: { cluster: route.params.cluster as string, namespace: object.namespace, release: object.name },
    })
    return
  }
  navigateToByKindKey(object.resourceType, object.name, { namespace: object.namespace || undefined })
}
</script>

<template>
  <!-- min-w-0 + wrap-anywhere: an image reference or URL has no spaces to break at and would widen the grid cell -->
  <div
    class="min-w-0 rounded-md border bg-card text-sm wrap-anywhere"
    :data-testid="`upgrade-finding-${finding.check}`"
    :data-severity="finding.severity"
    :data-open="open"
  >
    <button
      type="button"
      class="flex w-full items-start gap-2 px-3 py-2 text-left hover:bg-accent/50 rounded-md"
      :aria-expanded="open"
      data-testid="upgrade-finding-toggle"
      @click="$emit('toggle')"
    >
      <ChevronRight class="mt-0.5 size-3.5 shrink-0 text-muted-foreground transition-transform" :class="open && 'rotate-90'" />
      <component :is="icon" class="mt-0.5 size-4 shrink-0" :class="tone" :aria-label="severityLabel" />
      <span class="min-w-0 flex-1 font-medium">{{ finding.title }}</span>
      <span v-if="!open && objectCount > 0" class="shrink-0 text-xs text-muted-foreground">
        {{ objectCount }} {{ objectCount === 1 ? 'object' : 'objects' }}
      </span>
    </button>

    <div v-if="open" class="space-y-1.5 px-3 pb-2 pl-[2.6rem]" data-testid="upgrade-finding-body">
      <p v-if="finding.detail" class="text-muted-foreground">{{ finding.detail }}</p>
      <ul v-if="finding.evidence.length > 0" class="list-disc space-y-0.5 pl-4 text-xs" data-testid="upgrade-finding-evidence">
        <li v-for="(line, i) in finding.evidence" :key="i">{{ line }}</li>
      </ul>
      <p v-if="finding.action">
        <span v-if="finding.timing" class="text-xs font-medium text-muted-foreground">{{ TIMING_LABELS[finding.timing] }}:</span>
        {{ finding.action }}
      </p>
      <ul v-if="finding.objects.length > 0" class="flex flex-wrap gap-x-3 gap-y-1 pt-1 text-xs" data-testid="upgrade-finding-objects">
        <li v-for="(object, i) in objects" :key="`${i}-${object.kind}/${object.namespace}/${object.name}`">
          <button
            v-if="object.resourceType"
            type="button"
            class="hover:underline underline-offset-2"
            @click="goTo(object)"
          >
            <span class="text-muted-foreground">{{ object.kind }}</span>
            {{ object.namespace ? `${object.namespace}/` : '' }}{{ object.name }}
          </button>
          <span v-else>
            <span class="text-muted-foreground">{{ object.kind }}</span>
            {{ object.namespace ? `${object.namespace}/` : '' }}{{ object.name }}
          </span>
        </li>
        <li v-if="hidden > 0">
          <button type="button" class="text-muted-foreground hover:underline underline-offset-2" @click="expanded = true">
            Show {{ hidden }} more
          </button>
        </li>
        <li v-if="finding.moreObjects > 0" class="text-muted-foreground">and {{ finding.moreObjects }} more not listed</li>
      </ul>
    </div>
  </div>
</template>
