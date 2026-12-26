<!--
  AboutSection.vue — version, What's new (Desktop: the notes of every release,
  #whats-new, where the dialog's "All releases" and the sidebar version lead),
  and the third-party notices.

  THIS is the surface the licence obligations attach to. MIT and ISC require the notice to
  be included in copies, BSD to be reproduced in materials provided with the distribution,
  OFL to accompany the font; Apache-2.0 §4(d) allows a display "wherever such third-party
  notices normally appear", which is exactly here. None of them demands a forced screen —
  reachable and COMPLETE is the requirement, and complete is why this list is the whole
  manifest while the website carries a curated selection.

  Everything heavy is loaded on demand: the manifest (~180 entries) when the section is
  first opened, a licence text only when its modal is opened. Nothing here is in the
  startup chunk.
-->
<template>
  <div class="space-y-5">
    <div class="flex items-baseline gap-2">
      <span class="text-sm text-muted-foreground">Version</span>
      <span class="font-mono text-sm text-foreground">{{ appVersion }}</span>
    </div>

    <div v-if="isDesktop" id="whats-new" class="space-y-2 scroll-mt-4">
      <h3 class="text-sm font-medium text-foreground">What's new</h3>
      <WhatsNewHistory />
    </div>

    <div class="space-y-2">
      <div class="flex items-baseline justify-between gap-2">
        <h3 class="text-sm font-medium text-foreground">Open-source components</h3>
        <span class="text-xs text-muted-foreground">
          {{ notices.length ? `${notices.length} components` : 'loading…' }}
        </span>
      </div>
      <p class="text-xs text-muted-foreground">
        VorPilot is built on open-source software. Select a license to read its full text
        and the copyright notices of the components under it.
      </p>

      <div class="space-y-1">
        <div
          v-for="group in groups"
          :key="group.license"
          class="overflow-hidden rounded-md border border-border"
        >
          <div class="flex items-center gap-2 px-3 py-2">
            <button
              type="button"
              class="flex flex-1 items-center gap-2 text-left"
              :aria-expanded="expanded === group.license"
              @click="toggle(group.license)"
            >
              <ChevronRight
                class="size-3.5 shrink-0 text-muted-foreground transition-transform"
                :class="expanded === group.license && 'rotate-90'"
              />
              <span class="font-mono text-xs text-foreground">{{ group.license }}</span>
              <span class="text-xs text-muted-foreground">{{ group.items.length }}</span>
            </button>
            <button
              type="button"
              class="shrink-0 text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
              @click="openLicense(group.license)"
            >
              License text
            </button>
          </div>

          <!--
            The component names ARE the notice: the complete list of bundled components,
            with versions, licenses and copyright notices — a list of licence groups with
            counts is not that. Each holder line sits next to the component it belongs to
            rather than in a deduplicated block, which is what MIT and BSD actually ask to
            be reproduced.
          -->
          <ul v-if="expanded === group.license" class="border-t border-border">
            <li
              v-for="item in group.items"
              :key="`${item.source}:${item.name}`"
              class="border-b border-border/50 px-3 py-1.5 last:border-b-0"
            >
              <div class="flex items-baseline justify-between gap-3">
                <span class="break-all font-mono text-xs text-foreground">{{ item.name }}</span>
                <span class="shrink-0 font-mono text-[11px] text-muted-foreground">{{ item.version }}</span>
              </div>
              <p v-if="item.copyright" class="mt-0.5 whitespace-pre-line break-words text-[11px] leading-snug text-muted-foreground">
                {{ item.copyright }}
              </p>
            </li>
          </ul>
        </div>
      </div>
    </div>

    <Dialog v-model:open="licenseOpen">
      <DialogScrollContent class="max-w-2xl">
        <DialogHeader>
          <DialogTitle class="font-mono text-base">{{ activeLicense }}</DialogTitle>
        </DialogHeader>
        <div class="space-y-4">
          <div v-if="activeCopyrights.length" class="space-y-1">
            <p class="text-xs font-medium text-foreground">Copyright notices</p>
            <p
              v-for="line in activeCopyrights"
              :key="line"
              class="whitespace-pre-line font-mono text-xs leading-relaxed text-muted-foreground"
            >
              {{ line }}
            </p>
          </div>
          <pre class="whitespace-pre-wrap font-mono text-xs leading-relaxed text-muted-foreground">{{ activeText }}</pre>
        </div>
      </DialogScrollContent>
    </Dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ChevronRight } from 'lucide-vue-next'
import { Dialog, DialogHeader, DialogScrollContent, DialogTitle } from '@/components/ui/dialog'
import { isDesktopMode } from '@/composables/usePlatform'
import WhatsNewHistory from '@/features/whatsnew/WhatsNewHistory.vue'

interface Notice {
  name: string
  version: string
  license: string
  copyright: string
  source: string
}

const appVersion = import.meta.env.VITE_APP_VERSION ?? 'dev'
/** What's new tells about the Desktop app's releases only. */
const isDesktop = isDesktopMode()

const notices = ref<Notice[]>([])
const licenseOpen = ref(false)
const activeLicense = ref('')
const activeText = ref('')
const expanded = ref('')

function toggle(license: string): void {
  expanded.value = expanded.value === license ? '' : license
}

// Glob rather than a computed import path: Vite resolves dynamic imports statically, so a
// concatenated specifier would not be bundled at all.
//
// RELATIVE, not the `@` alias: import.meta.glob requires a pattern starting with '/' or
// './'. Some Vite versions resolve an alias here and others reject it outright, so the
// alias makes the build depend on which copy of Vite is running.
const licenseTexts = import.meta.glob('../../assets/licenses/*.txt', { query: '?raw', import: 'default' })

const groups = computed(() => {
  const byLicense = new Map<string, Notice[]>()
  for (const n of notices.value) {
    const list = byLicense.get(n.license)
    if (list) list.push(n)
    else byLicense.set(n.license, [n])
  }
  return [...byLicense.entries()]
    .map(([license, items]) => ({ license, items }))
    .sort((a, b) => b.items.length - a.items.length)
})

const activeCopyrights = computed(() => {
  const group = groups.value.find((g) => g.license === activeLicense.value)
  if (!group) return []
  // One holder can cover several packages; the notice only has to appear once.
  return [...new Set(group.items.map((i) => i.copyright).filter(Boolean))].sort()
})

onMounted(async () => {
  const mod = await import('@/assets/notices.generated.json')
  notices.value = (mod.default ?? mod) as Notice[]
})

/** Map "BSD-3-Clause" → assets/licenses/bsd-3-clause.txt. */
function textLoaderFor(license: string): (() => Promise<unknown>) | undefined {
  const slug = license.toLowerCase()
  const key = Object.keys(licenseTexts).find((p) => p.endsWith(`/${slug}.txt`))
  return key ? (licenseTexts[key] as () => Promise<unknown>) : undefined
}

async function openLicense(license: string): Promise<void> {
  activeLicense.value = license
  activeText.value = ''
  licenseOpen.value = true
  const loader = textLoaderFor(license)
  if (!loader) {
    // A compound identifier such as "(Apache-2.0 AND BSD-3-Clause)" has no single file;
    // the copyright notices above still show, and both texts are reachable under their own
    // entries in the list.
    activeText.value = 'See the individual licenses listed above.'
    return
  }
  activeText.value = (await loader()) as string
}
</script>
