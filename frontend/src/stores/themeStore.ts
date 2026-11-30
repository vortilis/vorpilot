/**
 * themeStore.ts - Theme management with localStorage persistence
 *
 * Supports 4 themes: dark, light, monokai, dracula
 * Theme is applied via data-theme attribute on document root
 */
import { defineStore } from 'pinia'
import { useStorage } from '@vueuse/core'
import { watch, computed } from 'vue'

export type ThemeName = 'dark' | 'light' | 'monokai' | 'dracula'

export const useThemeStore = defineStore('theme', () => {
  // Persisted to localStorage via @vueuse/core
  const theme = useStorage<ThemeName>('vorp-theme', 'dark')

  const themes: ThemeName[] = ['dark', 'light', 'monokai', 'dracula']

  const isDark = computed(() => theme.value !== 'light')

  // Apply theme to document when it changes
  watch(theme, (newTheme) => {
    // Set data-theme for CSS variable switching
    document.documentElement.setAttribute('data-theme', newTheme)

    // Toggle .dark class for Tailwind dark mode
    if (newTheme === 'light') {
      document.documentElement.classList.remove('dark')
    } else {
      document.documentElement.classList.add('dark')
    }
  }, { immediate: true })

  function setTheme(newTheme: ThemeName) {
    theme.value = newTheme
  }

  function cycleTheme() {
    const currentIndex = themes.indexOf(theme.value)
    const nextIndex = (currentIndex + 1) % themes.length
    theme.value = themes[nextIndex]
  }

  return {
    theme,
    themes,
    isDark,
    setTheme,
    cycleTheme,
  }
})
