<script setup lang="ts">
/**
 * CreateView — the create page of a kind (/c/:cluster/create/:resourceType?ns=,
 * the type being the kind's key, group.plural): its own form for a workload, a
 * ConfigMap, a Secret, a Service, an Ingress, a NetworkPolicy, a
 * PersistentVolumeClaim, a StorageClass, a HorizontalPodAutoscaler, a
 * PodDisruptionBudget, a Role, a ClusterRole or one of their bindings, a
 * ServiceAccount, a Namespace, a ResourceQuota or a LimitRange, and the
 * generic page for any other kind
 * people create by hand. Finds what it creates from the URL
 * (useCreateTarget: discovery, once), then mounts the kind's page. ?ns= is
 * read once here as the namespace to start with; the route's view is keyed on
 * its path alone (meta.queryNotTarget), so a namespace switch in the sidebar
 * never remounts the form.
 *
 * A kind the cluster does not serve, or that is not created by hand, goes to
 * its list (to the cluster's start page when it has none), with a
 * notification saying why. A bare plural that several API groups serve (an
 * older link, a link typed by hand) offers each group to create in; with
 * one creatable group the page simply opens it. Every way out keeps the
 * namespace the page was opened with (?ns=), else the sidebar's, and replaces
 * this address, so Back skips it.
 */
import { computed, watch } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { Loader2 } from 'lucide-vue-next'
import { useNotifications } from '@/composables/useNotifications'
import { useContextStore } from '@/stores/contextStore'
import WorkloadCreatePage from '../components/createWorkload/WorkloadCreatePage.vue'
import GenericCreatePage from '../components/createPage/GenericCreatePage.vue'
import ConfigMapCreatePage from '../components/createPage/ConfigMapCreatePage.vue'
import SecretCreatePage from '../components/createPage/SecretCreatePage.vue'
import ServiceCreatePage from '../components/createPage/ServiceCreatePage.vue'
import IngressCreatePage from '../components/createPage/IngressCreatePage.vue'
import PvcCreatePage from '../components/createPage/PvcCreatePage.vue'
import HpaCreatePage from '../components/createPage/HpaCreatePage.vue'
import NetworkPolicyCreatePage from '../components/createPage/NetworkPolicyCreatePage.vue'
import PdbCreatePage from '../components/createPage/PdbCreatePage.vue'
import RoleCreatePage from '../components/createPage/RoleCreatePage.vue'
import BindingCreatePage from '../components/createPage/BindingCreatePage.vue'
import StorageClassCreatePage from '../components/createPage/StorageClassCreatePage.vue'
import ServiceAccountCreatePage from '../components/createPage/ServiceAccountCreatePage.vue'
import NamespaceCreatePage from '../components/createPage/NamespaceCreatePage.vue'
import ResourceQuotaCreatePage from '../components/createPage/ResourceQuotaCreatePage.vue'
import LimitRangeCreatePage from '../components/createPage/LimitRangeCreatePage.vue'
import { useCreateTarget } from '../composables/useCreateTarget'
import { apiVersionOf, createPageLocation, leaveLocation } from '../createForm/createTargets'

const route = useRoute()
const router = useRouter()
const notifications = useNotifications()
const context = useContextStore()

// The route is keyed on its path: these stay for the page's life.
const clusterId = String(route.params.cluster)
const resourceType = String(route.params.resourceType)
const startNamespace = typeof route.query.ns === 'string' ? route.query.ns : ''

const { state } = useCreateTarget(computed(() => clusterId), computed(() => resourceType))

/** The namespace a way out keeps: the one this page was opened with, else the sidebar's. */
const keptNamespace = () => startNamespace || context.namespace || null

watch(state, current => {
  switch (current.status) {
    case 'missing':
      notifications.info(`No ${resourceType} in this cluster`)
      void router.replace(leaveLocation(clusterId, resourceType, keptNamespace()))
      break
    case 'not-creatable':
      notifications.info(`${current.kind} objects are not created by hand`)
      void router.replace(leaveLocation(clusterId, current.listKey, keptNamespace()))
      break
    case 'choice':
      if (current.candidates.length === 1) {
        void router.replace(createPageLocation(clusterId, current.candidates[0], keptNamespace()))
      }
      break
  }
}, { immediate: true })
</script>

<template>
  <template v-if="state.status === 'ready'">
    <WorkloadCreatePage
      v-if="state.page.family === 'workload'"
      :cluster-id="clusterId"
      :target="state.target"
      :kind="state.page.workload"
      :start-namespace="startNamespace"
    />
    <GenericCreatePage
      v-else-if="state.page.family === 'generic'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <ServiceCreatePage
      v-else-if="state.page.name === 'Service'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <IngressCreatePage
      v-else-if="state.page.name === 'Ingress'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <PvcCreatePage
      v-else-if="state.page.name === 'PersistentVolumeClaim'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <HpaCreatePage
      v-else-if="state.page.name === 'HorizontalPodAutoscaler'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <NetworkPolicyCreatePage
      v-else-if="state.page.name === 'NetworkPolicy'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <PdbCreatePage
      v-else-if="state.page.name === 'PodDisruptionBudget'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <RoleCreatePage
      v-else-if="state.page.name === 'Role' || state.page.name === 'ClusterRole'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <BindingCreatePage
      v-else-if="state.page.name === 'RoleBinding' || state.page.name === 'ClusterRoleBinding'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <ConfigMapCreatePage
      v-else-if="state.page.name === 'ConfigMap'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <SecretCreatePage
      v-else-if="state.page.name === 'Secret'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <StorageClassCreatePage
      v-else-if="state.page.name === 'StorageClass'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <ServiceAccountCreatePage
      v-else-if="state.page.name === 'ServiceAccount'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <NamespaceCreatePage
      v-else-if="state.page.name === 'Namespace'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <ResourceQuotaCreatePage
      v-else-if="state.page.name === 'ResourceQuota'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
    <LimitRangeCreatePage
      v-else-if="state.page.name === 'LimitRange'"
      :cluster-id="clusterId"
      :target="state.target"
      :start-namespace="startNamespace"
    />
  </template>
  <div
    v-else-if="state.status === 'choice' && state.candidates.length > 1"
    class="mx-auto flex max-w-xl flex-col gap-3 px-6 py-8 text-sm"
    data-testid="create-choice"
  >
    <p>{{ resourceType }} is served by several API groups. Create it in:</p>
    <ul class="flex flex-col gap-2">
      <li v-for="candidate in state.candidates" :key="candidate.group">
        <RouterLink
          :to="createPageLocation(clusterId, candidate, keptNamespace())"
          replace
          class="text-primary hover:underline"
        >
          {{ candidate.kind }}
          <span class="font-mono text-xs text-muted-foreground">{{ apiVersionOf(candidate) }}</span>
        </RouterLink>
      </li>
    </ul>
  </div>
  <div v-else class="flex h-full items-center justify-center gap-2 text-sm text-muted-foreground">
    <Loader2 class="size-4 animate-spin" />
    Loading…
  </div>
</template>
