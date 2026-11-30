<!--
  ExtensionBanners.vue — the installed extension's layout banners
  (FrontendExtension.layoutBanners), in their order; nothing without an
  extension. AppLayout mounts it in-flow at the top of SidebarInset, so a
  banner never overlays the fixed Sidebar.
-->
<template>
  <component :is="banner" v-for="(banner, i) in banners" :key="i" />
</template>

<script setup lang="ts">
import { extension } from '@/extensions/registry'

const banners = extension().layoutBanners ?? []
</script>
