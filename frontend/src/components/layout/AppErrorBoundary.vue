/**
 * AppErrorBoundary - Global error boundary for Vue app
 *
 * Catches uncaught errors from child components using onErrorCaptured.
 * Shows recovery UI with reload button when error occurs.
 * In development mode, displays error details for debugging.
 */
<script setup lang="ts">
import { ref, onErrorCaptured } from 'vue'
import { AlertTriangle, RefreshCw } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { reloadApp, isDesktopMode } from '@/composables/usePlatform'

const hasError = ref(false)
const errorMessage = ref('')
const errorStack = ref('')
const componentInfo = ref('')

const isDev = import.meta.env.DEV

onErrorCaptured((error, instance, info) => {
  console.error('[AppErrorBoundary] Caught error:', error)
  console.error('[AppErrorBoundary] Component:', instance)
  console.error('[AppErrorBoundary] Info:', info)

  hasError.value = true
  errorMessage.value = error instanceof Error ? error.message : String(error)
  errorStack.value = error instanceof Error ? error.stack || '' : ''
  componentInfo.value = info

  // Return false to stop error propagation
  return false
})

function handleReload() {
  reloadApp()
}
</script>

<template>
  <!-- Error state: full-screen recovery UI -->
  <div
    v-if="hasError"
    class="fixed inset-0 z-50 flex items-center justify-center bg-background"
  >
    <div class="max-w-md w-full mx-4 text-center space-y-6">
      <!-- Icon -->
      <div class="flex justify-center">
        <div class="p-4 rounded-full bg-destructive/10">
          <AlertTriangle class="size-12 text-destructive" />
        </div>
      </div>

      <!-- Message -->
      <div class="space-y-2">
        <h1 class="text-xl font-semibold text-foreground">
          Something went wrong
        </h1>
        <p class="text-muted-foreground">
          The application encountered an unexpected error.
          {{ isDesktopMode() ? 'Click below to reload.' : 'Refresh the page to try again.' }}
        </p>
      </div>

      <!-- Reload button -->
      <Button @click="handleReload" size="lg" class="gap-2">
        <RefreshCw class="size-4" />
        Reload App
      </Button>

      <!-- Error details (dev only) -->
      <div
        v-if="isDev && (errorMessage || errorStack)"
        class="mt-8 text-left p-4 rounded-lg bg-muted/50 border border-border"
      >
        <p class="text-xs font-medium text-muted-foreground mb-2">
          Error Details (dev only)
        </p>
        <p class="text-sm font-mono text-destructive break-words">
          {{ errorMessage }}
        </p>
        <p v-if="componentInfo" class="text-xs text-muted-foreground mt-2">
          Component: {{ componentInfo }}
        </p>
        <pre
          v-if="errorStack"
          class="mt-3 text-xs text-muted-foreground overflow-auto max-h-40 whitespace-pre-wrap"
        >{{ errorStack }}</pre>
      </div>
    </div>
  </div>

  <!-- Normal state: render children -->
  <slot v-else />
</template>
