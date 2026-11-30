<template>
  <!--
    SubjectsSection — RoleBinding/ClusterRoleBinding: roleRef display + subjects table.
    Self-hides when subjects is absent.
  -->
  <fieldset v-if="subjects.length > 0 || roleRef" class="section-card">
    <legend class="section-title">Subjects</legend>

    <!-- RoleRef -->
    <div v-if="roleRef" class="mb-3 text-sm">
      <span class="text-muted-foreground text-xs uppercase tracking-wide mr-2">Role Ref</span>
      <ResourceRefLink :link="roleRefLink">
        <span class="font-mono">{{ roleRef }}</span>
      </ResourceRefLink>
    </div>

    <!-- Subjects table -->
    <table v-if="subjects.length > 0" class="detail-table">
      <thead>
        <tr>
          <th class="detail-th">Kind</th>
          <th class="detail-th">Name</th>
          <th class="detail-th">Namespace</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(s, i) in subjects" :key="i" class="detail-row">
          <td class="detail-td text-muted-foreground">{{ s.kind }}</td>
          <td class="detail-td font-mono">
            <ResourceRefLink :link="s.kind === 'ServiceAccount' ? { kind: 'ServiceAccount', name: s.name, namespace: s.namespace } : null">
              {{ s.name }}
            </ResourceRefLink>
          </td>
          <td class="detail-td text-muted-foreground">{{ s.namespace ?? '—' }}</td>
        </tr>
      </tbody>
    </table>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * SubjectsSection — renders roleRef and subjects for RoleBinding / ClusterRoleBinding.
 * Registered via 'subjects' SectionType.
 */
import { computed } from 'vue'
import ResourceRefLink from '@/components/ResourceRefLink.vue'
import type { ResourceLink } from '@/utils/resourceLinkRegistry'
import type { ParsedResource } from '@/composables/useResourceDetail'

const props = defineProps<{ resource: ParsedResource }>()

interface Subject { kind: string; name: string; namespace?: string }

const roleRef = computed<string | null>(() => {
  const ref = (props.resource as unknown as Record<string, unknown>).roleRef as Record<string, string> | undefined
  if (!ref) return null
  return `${ref.kind}/${ref.name}`
})

const roleRefLink = computed<ResourceLink | null>(() => {
  if (!roleRef.value) return null
  const slashIdx = roleRef.value.indexOf('/')
  if (slashIdx === -1) return null
  return {
    kind: roleRef.value.slice(0, slashIdx),
    name: roleRef.value.slice(slashIdx + 1),
    // Roles are namespaced, ClusterRoles are not
    namespace: roleRef.value.startsWith('ClusterRole') ? undefined : props.resource.metadata.namespace,
  }
})

const subjects = computed<Subject[]>(() => {
  const raw = (props.resource as unknown as Record<string, unknown>).subjects
  if (!Array.isArray(raw)) return []
  return (raw as Record<string, unknown>[]).map(s => ({
    kind: (s.kind as string) ?? '—',
    name: (s.name as string) ?? '—',
    namespace: s.namespace as string | undefined,
  }))
})
</script>
