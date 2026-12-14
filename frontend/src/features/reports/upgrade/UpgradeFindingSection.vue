<!--
  UpgradeFindingSection — a group of findings on the Upgrade tab (the cluster
  as it is, one step, the add-ons' APIs): a heading, an Expand all / Collapse
  all toggle, and the cards in a grid of one to three columns, each aligned to
  the top of its row so an opened card grows its own row only. Blockers start
  open, the rest folded (openByDefault); the section keeps which are open
  while its findings stay the same.
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { UpgradeFinding } from '@/services/adapters/types-upgrade'
import UpgradeFindingCard from './UpgradeFindingCard.vue'
import { openByDefault } from './upgradeView'

const props = defineProps<{ title: string; findings: UpgradeFinding[] }>()

// Reset only when the findings themselves change: a target switch or a kept
// report hands over new arrays of the same findings, and what the user opened
// stays open.
const signature = computed(() => props.findings.map((f) => `${f.check}\n${f.step}\n${f.title}`).join('\n\n'))
const opened = ref<boolean[]>([])
watch(signature, () => { opened.value = props.findings.map(openByDefault) }, { immediate: true })

const allOpen = computed(() => opened.value.length > 0 && opened.value.every(Boolean))

function toggle(index: number) {
  opened.value[index] = !opened.value[index]
}

function toggleAll() {
  const next = !allOpen.value
  opened.value = opened.value.map(() => next)
}
</script>

<template>
  <section class="space-y-2">
    <div class="flex flex-wrap items-baseline gap-x-3">
      <h3 class="text-sm font-semibold">{{ title }}</h3>
      <slot name="badges" />
      <span class="flex-1" />
      <button
        v-if="findings.length > 1"
        type="button"
        class="text-xs text-muted-foreground hover:underline underline-offset-2"
        data-testid="upgrade-section-toggle-all"
        @click="toggleAll"
      >
        {{ allOpen ? 'Collapse all' : 'Expand all' }}
      </button>
    </div>
    <slot name="empty" v-if="findings.length === 0" />
    <div v-else class="grid grid-cols-1 items-start gap-2 lg:grid-cols-2 2xl:grid-cols-3">
      <UpgradeFindingCard
        v-for="(finding, i) in findings"
        :key="`${finding.check}-${finding.title}-${i}`"
        :finding="finding"
        :open="opened[i] ?? false"
        @toggle="toggle(i)"
      />
    </div>
  </section>
</template>
