<script setup lang="ts">
/**
 * PodSecurityEditor — Pod Security admission of a new Namespace: a level for
 * each mode (Enforce, Warn, Audit), with what the mode does, what "Not set"
 * means and what the chosen level allows, and the preset button. The levels
 * are labels (podSecurity.ts), written through the Labels rows: a label typed
 * there shows here, a level the admission plugin would refuse shows as typed
 * with its error.
 */
import { inject } from 'vue'
import { Button } from '@/components/ui/button'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import {
  LEVEL_CHOICES, LEVEL_HINTS, MODE_HINTS, MODE_TITLES, NOT_SET_HINTS, PRESET_TEXT, PSA_MODES, applyPodSecurityPreset,
  levelErrorKey, levelOf, setLevel, type PsaMode,
} from '../../createForm/podSecurity'

const { doc } = inject(FORM_DOC)!

// The menu's value for "Not set": an empty value is no radio item.
const NOT_SET = 'not-set'

function options(mode: PsaMode): { value: string; label: string }[] {
  const out = LEVEL_CHOICES.map(choice => ({ value: choice.value || NOT_SET, label: choice.label }))
  const typed = levelOf(doc, mode)
  if (typed && !out.some(option => option.value === typed)) out.push({ value: typed, label: `${typed} (typed in Labels)` })
  return out
}

function chosen(mode: PsaMode): string {
  return levelOf(doc, mode) || NOT_SET
}

function choose(mode: PsaMode, value: string): void {
  // The typed level's own option is the current value: picking it changes nothing.
  const known = LEVEL_CHOICES.find(choice => (choice.value || NOT_SET) === value)
  if (!known || value === chosen(mode)) return
  setLevel(doc, mode, known.value)
}

function hint(mode: PsaMode): string {
  const level = levelOf(doc, mode)
  if (!level) return NOT_SET_HINTS[mode]
  return (LEVEL_HINTS as Record<string, string>)[level] ?? ''
}
</script>

<template>
  <section class="flex flex-col gap-2" data-testid="pod-security">
    <div class="flex items-center justify-between gap-3">
      <h2 class="text-sm font-medium">Pod Security</h2>
      <Button variant="outline" size="sm" data-testid="pod-security-preset" @click="applyPodSecurityPreset(doc)">
        {{ PRESET_TEXT }}
      </Button>
    </div>
    <div class="grid grid-cols-3 items-start gap-4">
      <div v-for="mode in PSA_MODES" :key="mode" class="flex flex-col gap-1.5" :data-testid="`pod-security-${mode}`">
        <span class="text-sm">{{ MODE_TITLES[mode] }}</span>
        <ChoiceMenu
          :model-value="chosen(mode)" wide :name="MODE_TITLES[mode]" :options="options(mode)"
          :invalid="Boolean(doc.errors[levelErrorKey(mode)])"
          @update:model-value="value => choose(mode, value)"
        />
        <p v-if="doc.errors[levelErrorKey(mode)]" class="text-xs text-destructive">{{ doc.errors[levelErrorKey(mode)] }}</p>
        <p class="text-xs text-muted-foreground">{{ MODE_HINTS[mode] }} {{ hint(mode) }}</p>
      </div>
    </div>
  </section>
</template>
