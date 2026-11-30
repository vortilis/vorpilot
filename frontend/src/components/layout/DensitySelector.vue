/**
 * DensitySelector - Zoom slider with native range input
 *
 * UI: Zoom  -  ──●──  +
 *
 * 5 levels: compact, default, comfortable, large, max
 * Uses native range input for dragging and keyboard support.
 */
<script setup lang="ts">
import { computed } from 'vue'
import { storeToRefs } from 'pinia'
import { useDensityStore } from '@/stores/densityStore'
import { Minus, Plus } from 'lucide-vue-next'

const densityStore = useDensityStore()
const { currentIndex, canIncrease, canDecrease } = storeToRefs(densityStore)

// Tooltip showing current level name
const levelTitle = computed(() => {
  const names = ['Compact', 'Default', 'Comfortable', 'Large', 'Maximum']
  return names[currentIndex.value] || ''
})

function onSliderChange(event: Event) {
  const value = parseInt((event.target as HTMLInputElement).value, 10)
  densityStore.setDensity(densityStore.densities[value])
}
</script>

<template>
  <div
    class="inline-flex items-center gap-1.5 text-muted-foreground"
    role="group"
    aria-label="Zoom"
  >
    <span class="text-xs font-medium">Zoom</span>

    <button
      type="button"
      :disabled="!canDecrease"
      title="Decrease zoom"
      class="zoom-btn"
      @click="densityStore.decrease()"
    >
      <Minus class="size-3" />
    </button>

    <input
      type="range"
      class="zoom-slider"
      min="0"
      max="4"
      step="1"
      :value="currentIndex"
      :title="levelTitle"
      @input="onSliderChange"
    >

    <button
      type="button"
      :disabled="!canIncrease"
      title="Increase zoom"
      class="zoom-btn"
      @click="densityStore.increase()"
    >
      <Plus class="size-3" />
    </button>
  </div>
</template>

<style scoped>
.zoom-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 4px;
  background: var(--muted);
  color: var(--muted-foreground);
  transition: all 0.15s ease;
}

.zoom-btn:hover:not(:disabled) {
  background: var(--accent);
  color: var(--foreground);
}

.zoom-btn:disabled {
  opacity: 0.3;
  cursor: not-allowed;
}

/* Range slider styling */
.zoom-slider {
  width: 50px;
  height: 16px;
  cursor: pointer;
  -webkit-appearance: none;
  appearance: none;
  background: transparent;
}

/* Track - WebKit (Chrome, Safari, Edge) */
.zoom-slider::-webkit-slider-runnable-track {
  width: 100%;
  height: 3px;
  background: var(--muted-foreground);
  opacity: 0.4;
  border-radius: 2px;
}

/* Track - Firefox */
.zoom-slider::-moz-range-track {
  width: 100%;
  height: 3px;
  background: var(--muted-foreground);
  opacity: 0.4;
  border-radius: 2px;
}

/* Thumb - WebKit */
.zoom-slider::-webkit-slider-thumb {
  -webkit-appearance: none;
  appearance: none;
  width: 14px;
  height: 14px;
  background: var(--foreground);
  border-radius: 50%;
  border: none;
  margin-top: -5.5px; /* (14 - 3) / 2 to center on track */
  cursor: grab;
  transition: transform 0.1s ease;
}

.zoom-slider::-webkit-slider-thumb:hover {
  transform: scale(1.15);
}

.zoom-slider::-webkit-slider-thumb:active {
  cursor: grabbing;
  transform: scale(1.1);
}

/* Thumb - Firefox */
.zoom-slider::-moz-range-thumb {
  width: 14px;
  height: 14px;
  background: var(--foreground);
  border-radius: 50%;
  border: none;
  cursor: grab;
  transition: transform 0.1s ease;
}

.zoom-slider::-moz-range-thumb:hover {
  transform: scale(1.15);
}

.zoom-slider::-moz-range-thumb:active {
  cursor: grabbing;
  transform: scale(1.1);
}

/* Focus state */
.zoom-slider:focus {
  outline: none;
}

.zoom-slider:focus-visible::-webkit-slider-thumb {
  box-shadow: 0 0 0 2px var(--background), 0 0 0 4px var(--ring);
}

.zoom-slider:focus-visible::-moz-range-thumb {
  box-shadow: 0 0 0 2px var(--background), 0 0 0 4px var(--ring);
}
</style>
