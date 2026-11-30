<template>
  <!--
    NetworkPolicyRulesSection — NetworkPolicy: podSelector, policyTypes, ingress/egress rules.
    Self-hides when spec is absent.
  -->
  <fieldset v-if="hasContent" class="section-card">
    <legend class="section-title">Network Policy Rules</legend>

    <!-- Pod Selector -->
    <div class="mb-3">
      <span class="text-xs text-muted-foreground uppercase tracking-wide mr-2">Pod Selector</span>
      <template v-if="podSelectorChips.length > 0">
        <span v-for="chip in podSelectorChips" :key="chip" class="chip chip--label mr-1">{{ chip }}</span>
      </template>
      <span v-else class="text-xs text-muted-foreground">(all pods)</span>
    </div>

    <!-- Policy Types -->
    <div v-if="policyTypes.length > 0" class="mb-3">
      <span class="text-xs text-muted-foreground uppercase tracking-wide mr-2">Policy Types</span>
      <span v-for="pt in policyTypes" :key="pt" class="chip chip--label mr-1">{{ pt }}</span>
    </div>

    <!-- Ingress Rules -->
    <template v-if="ingressRows.length > 0">
      <p class="text-xs text-muted-foreground mb-1">Ingress</p>
      <table class="detail-table mb-3">
        <thead>
          <tr>
            <th class="detail-th">From (Peers)</th>
            <th class="detail-th">Ports</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(row, i) in ingressRows" :key="'i-' + i" class="detail-row">
            <td class="detail-td">
              <span v-for="peer in row.peers" :key="peer" class="chip chip--label mr-1 text-xs">{{ peer }}</span>
              <span v-if="row.peers.length === 0" class="text-muted-foreground text-xs">any</span>
            </td>
            <td class="detail-td font-mono text-sm">{{ row.ports || 'any' }}</td>
          </tr>
        </tbody>
      </table>
    </template>

    <!-- Egress Rules -->
    <template v-if="egressRows.length > 0">
      <p class="text-xs text-muted-foreground mb-1">Egress</p>
      <table class="detail-table">
        <thead>
          <tr>
            <th class="detail-th">To (Peers)</th>
            <th class="detail-th">Ports</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(row, i) in egressRows" :key="'e-' + i" class="detail-row">
            <td class="detail-td">
              <span v-for="peer in row.peers" :key="peer" class="chip chip--label mr-1 text-xs">{{ peer }}</span>
              <span v-if="row.peers.length === 0" class="text-muted-foreground text-xs">any</span>
            </td>
            <td class="detail-td font-mono text-sm">{{ row.ports || 'any' }}</td>
          </tr>
        </tbody>
      </table>
    </template>
  </fieldset>
</template>

<script setup lang="ts">
/**
 * NetworkPolicyRulesSection — renders spec.podSelector, spec.policyTypes,
 * spec.ingress[].from+ports, spec.egress[].to+ports.
 * Registered via 'networkpolicy-rules' SectionType.
 */
import { computed } from 'vue'
import type { ParsedResource } from '@/composables/useResourceDetail'
// computeSelectorChips not reused here — NetworkPolicy uses spec.podSelector.matchLabels (different path)

const props = defineProps<{ resource: ParsedResource }>()

interface PolicyRow { peers: string[]; ports: string }

// Serialize podSelector as chips from spec.podSelector.matchLabels
const podSelectorChips = computed<string[]>(() => {
  const sel = (props.resource.spec as Record<string, unknown> | undefined)?.podSelector as Record<string, unknown> | undefined
  if (!sel) return []
  const ml = sel.matchLabels as Record<string, string> | undefined
  if (!ml) return []
  return Object.entries(ml).map(([k, v]) => `${k}=${v}`)
})

const policyTypes = computed<string[]>(() => {
  const raw = (props.resource.spec as Record<string, unknown> | undefined)?.policyTypes
  return Array.isArray(raw) ? (raw as string[]) : []
})

// Parse peer chips from podSelector/namespaceSelector matchLabels or ipBlock CIDR
function parsePolicyRules(ruleArray: unknown, peerKey: 'from' | 'to'): PolicyRow[] {
  if (!Array.isArray(ruleArray)) return []
  return (ruleArray as Record<string, unknown>[]).map(rule => {
    const peers: string[] = []
    const peerList = rule[peerKey] as Record<string, unknown>[] | undefined
    for (const p of peerList ?? []) {
      if (p.ipBlock) {
        const ipb = p.ipBlock as Record<string, string>
        peers.push(`cidr:${ipb.cidr}`)
      } else if (p.podSelector) {
        const ml = (p.podSelector as Record<string, Record<string, string>>).matchLabels
        if (ml) peers.push(...Object.entries(ml).map(([k, v]) => `pod:${k}=${v}`))
        else peers.push('pod:any')
      } else if (p.namespaceSelector) {
        const ml = (p.namespaceSelector as Record<string, Record<string, string>>).matchLabels
        if (ml) peers.push(...Object.entries(ml).map(([k, v]) => `ns:${k}=${v}`))
        else peers.push('ns:any')
      }
    }
    const portList = rule.ports as Record<string, unknown>[] | undefined
    const portsStr = (portList ?? []).map(p => {
      const proto = (p.protocol as string) ?? 'TCP'
      const port = p.port != null ? String(p.port) : 'any'
      return `${proto}:${port}`
    }).join(', ')
    return { peers, ports: portsStr }
  })
}

const ingressRows = computed(() => parsePolicyRules(
  (props.resource.spec as Record<string, unknown> | undefined)?.ingress, 'from'
))
const egressRows = computed(() => parsePolicyRules(
  (props.resource.spec as Record<string, unknown> | undefined)?.egress, 'to'
))

const hasContent = computed(() =>
  podSelectorChips.value.length > 0 || policyTypes.value.length > 0 ||
  ingressRows.value.length > 0 || egressRows.value.length > 0
)
</script>
