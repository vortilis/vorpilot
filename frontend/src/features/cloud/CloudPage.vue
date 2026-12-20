<!--
  CloudPage — /kubeconfig/cloud: the "Add from cloud" wizard, or with
  ?mode=sync the sync of what it wrote (CloudSyncView). One route for both:
  they share the jobs Go runs one at a time.
-->
<script setup lang="ts">
import { useRoute } from 'vue-router'
import CloudSyncView from './CloudSyncView.vue'
import CloudWizardView from './CloudWizardView.vue'

const route = useRoute()
</script>

<template>
  <CloudSyncView v-if="route.query.mode === 'sync'" />
  <CloudWizardView v-else />
</template>
