/**
 * ClusterPlaceholder - Shown when no cluster is selected
 */
<script setup lang="ts">
import { Server } from 'lucide-vue-next'
</script>

<template>
  <div class="flex h-full items-center justify-center">
    <div class="text-center text-muted-foreground">
      <Server class="mx-auto mb-4 h-12 w-12 opacity-50" />
      <p class="text-lg font-medium">Select a cluster</p>
      <p class="text-sm">Choose a cluster from the sidebar to view resources</p>
    </div>
  </div>
</template>
