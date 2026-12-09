<script setup lang="ts">
/**
 * WhatsNewHistory — Settings → About → What's new: the notes of every
 * release up to the running one, newest first, each opened on its own (the
 * newest open). Whole releases, without the dialog's limits. A link opens its
 * screen; that screen's back button returns here.
 */
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { ChevronRight } from 'lucide-vue-next'
import { RELEASES, type ReleaseItem } from './releases'
import { releasesUpTo } from './whatsNew'
import { itemPath } from './itemView'
import WhatsNewItems from './WhatsNewItems.vue'

const router = useRouter()
const version = import.meta.env.VITE_APP_VERSION ?? 'dev'
const releases = releasesUpTo(RELEASES, version)
const expanded = ref(new Set(releases.length ? [releases[0].version] : []))

function toggle(v: string): void {
  const next = new Set(expanded.value)
  if (!next.delete(v)) next.add(v)
  expanded.value = next
}

function go(item: ReleaseItem): void {
  const path = itemPath(item)
  if (path) void router.push(path)
}
</script>

<template>
  <div class="space-y-1" data-testid="whats-new-history">
    <p v-if="releases.length === 0" class="text-xs text-muted-foreground">No release notes in this build.</p>
    <div v-for="release in releases" :key="release.version" class="overflow-hidden rounded-md border border-border">
      <button
        type="button"
        class="flex w-full items-center gap-2 px-3 py-2 text-left"
        :aria-expanded="expanded.has(release.version)"
        :data-testid="`whats-new-history-${release.version}`"
        @click="toggle(release.version)"
      >
        <ChevronRight class="size-3.5 shrink-0 text-muted-foreground transition-transform" :class="expanded.has(release.version) && 'rotate-90'" />
        <span class="font-mono text-xs text-foreground">{{ release.version }}</span>
        <span v-if="release.version === version" class="text-xs text-muted-foreground">this version</span>
      </button>
      <div v-if="expanded.has(release.version)" class="border-t border-border p-2">
        <WhatsNewItems :items="release.items" :also="release.also.map(text => ({ text }))" also-title="Also" @go="go" />
      </div>
    </div>
  </div>
</template>
