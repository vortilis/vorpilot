/**
 * densityStore.ts - UI density management with localStorage persistence
 *
 * Supports 5 density levels: compact, default, comfortable, large, max
 * Density is applied via data-density attribute on document root
 *
 * CSS Variables affected:
 * - font-size (root)
 * - --table-row-height
 * - --table-header-height
 * - --table-cell-padding-y
 * - --table-cell-padding-x
 */
import { defineStore } from 'pinia'
import { useStorage } from '@vueuse/core'
import { watch, ref, computed } from 'vue'

export type DensityLevel = 'compact' | 'default' | 'comfortable' | 'large' | 'max'

export const useDensityStore = defineStore('density', () => {
  // Persisted to localStorage via @vueuse/core
  const density = useStorage<DensityLevel>('vorp-density', 'default')

  // Increment when density changes to trigger re-reads of CSS variables
  const densityVersion = ref(0)

  // Ordered from smallest to largest
  const densities: DensityLevel[] = ['compact', 'default', 'comfortable', 'large', 'max']

  // Current index in densities array (0 = compact, 4 = max)
  const currentIndex = computed(() => densities.indexOf(density.value))

  // Can increase/decrease?
  const canIncrease = computed(() => currentIndex.value < densities.length - 1)
  const canDecrease = computed(() => currentIndex.value > 0)

  // Apply density to document when it changes
  watch(density, (newDensity) => {
    if (newDensity === 'default') {
      // Remove attribute for default (uses :root values)
      document.documentElement.removeAttribute('data-density')
    } else {
      document.documentElement.setAttribute('data-density', newDensity)
    }
    // Increment version to signal components to re-read CSS vars
    densityVersion.value++
  }, { immediate: true })

  function setDensity(newDensity: DensityLevel) {
    density.value = newDensity
  }

  function cycleDensity() {
    const idx = densities.indexOf(density.value)
    const nextIndex = (idx + 1) % densities.length
    density.value = densities[nextIndex]
  }

  /** Increase zoom (towards max) */
  function increase() {
    if (canIncrease.value) {
      density.value = densities[currentIndex.value + 1]
    }
  }

  /** Decrease zoom (towards compact) */
  function decrease() {
    if (canDecrease.value) {
      density.value = densities[currentIndex.value - 1]
    }
  }

  return {
    density,
    densities,
    densityVersion,
    currentIndex,
    canIncrease,
    canDecrease,
    setDensity,
    cycleDensity,
    increase,
    decrease,
  }
})
