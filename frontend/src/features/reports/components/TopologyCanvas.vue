/**
 * TopologyCanvas - Vue Flow graph visualization with smart grouping
 *
 * Uses dagre for automatic layout with rank-based grouping.
 * Nodes of the same Kind are grouped into containers when count >= 6.
 * Grid size adapts based on node count:
 * - 6-11: 2 cols, 12-17: 4 cols, 18-29: 6 cols, 30-53: 9 cols, 54+: 16 cols
 */
<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { VueFlow, type FitViewParams, type Node, type Edge, type NodeMouseEvent, type VueFlowStore } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { Controls } from '@vue-flow/controls'
import { MiniMap } from '@vue-flow/minimap'
import dagre from 'dagre'
import type { TopologyGraph, TopologyNode as TopologyNodeType, TopologyEdge as TopologyEdgeType } from '@/services/adapters/types'
import type { TopologySelection } from '../composables/useTopologySelection'
import TopologyNodeComponent from './nodes/TopologyNode.vue'
import GroupNode from './nodes/GroupNode.vue'
import TopologyEdge from './nodes/TopologyEdge.vue'
import { drawnEdges, notePlaces, type DrawnEdge, type EdgeTone } from '../lib/topologyEdges'
import { topologyPanelOpen } from '../composables/useTopology'

// Import Vue Flow styles
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import '@vue-flow/minimap/dist/style.css'

const props = defineProps<{
  graph: TopologyGraph
  selection: TopologySelection
}>()

const emit = defineEmits<{
  (e: 'node-click', nodeId: string): void
}>()

// Node dimensions for layout
const NODE_WIDTH = 200
const NODE_HEIGHT = 80
// Child node dimensions must match CSS in GroupNode.vue
const CHILD_NODE_WIDTH = 140  // matches max-width in .child-node
const CHILD_NODE_HEIGHT = 44  // ~44px with padding (py-1 = 4px each + ~36px content)
const GROUP_PADDING = 8       // p-2 = 8px
const GROUP_HEADER_HEIGHT = 24
const GROUP_GAP = 4           // gap-1 = 4px

// Grouping threshold - nodes are grouped when count >= this
const GROUP_THRESHOLD = 6

/**
 * Get grid columns based on node count.
 * Grid layout adapts to keep groups compact:
 * - 6-17:  2 cols (1x2, 2x2 blocks)
 * - 18-63: 3 cols (2x3, 3x3 blocks)
 * - 64+:   4 cols (4x4 blocks)
 */
function getGridCols(nodeCount: number): number {
  if (nodeCount >= 64) return 4 // 4x4 blocks
  if (nodeCount >= 18) return 3 // 2x3, 3x3 blocks
  return 2 // 1x2, 2x2 blocks
}

/**
 * Calculate group node dimensions based on child count
 */
function getGroupDimensions(nodeCount: number): { width: number; height: number } {
  const cols = getGridCols(nodeCount)
  const rows = Math.ceil(nodeCount / cols)

  const width = cols * CHILD_NODE_WIDTH + (cols - 1) * GROUP_GAP + GROUP_PADDING * 2
  const height = rows * CHILD_NODE_HEIGHT + (rows - 1) * GROUP_GAP + GROUP_PADDING * 2 + GROUP_HEADER_HEIGHT

  return { width, height }
}

/**
 * Rank mapping by resource Kind
 */
const KIND_RANK: Record<string, number> = {
  'Gateway': -2,
  'GatewayClass': -1,
  'ListenerSet': -1,
  'HTTPRoute': 0,
  'GRPCRoute': 0,
  'TLSRoute': 0,
  'TCPRoute': 0,
  'UDPRoute': 0,
  'Ingress': 0,
  'Service': 1,
  'NetworkPolicy': 1,
  'Deployment': 2,
  'StatefulSet': 2,
  'DaemonSet': 2,
  'Job': 2,
  'CronJob': 2,
  'HorizontalPodAutoscaler': 2,
  'ReplicaSet': 3,
  'Pod': 3,
  'ConfigMap': 4,
  'Secret': 4,
  'PersistentVolumeClaim': 4,
  'ServiceAccount': 4,
  'PersistentVolume': 5,
  'RoleBinding': 5,
  'ClusterRoleBinding': 5,
  'Role': 6,
  'ClusterRole': 6,
  'StorageClass': 6,
}

const DEFAULT_RANK = 3

function getKindFromId(nodeId: string): string {
  return nodeId.split('/')[0]
}

function getNodeRank(nodeId: string): number {
  const kind = getKindFromId(nodeId)
  return KIND_RANK[kind] ?? DEFAULT_RANK
}

interface NodeGroup {
  kind: string
  nodes: TopologyNodeType[]
  groupId: string
}

interface LayoutResult {
  nodes: Node[]
  edges: Edge[]
}

/**
 * Group nodes by Kind and determine which should be grouped
 */
function groupNodes(nodes: TopologyNodeType[]): { groups: NodeGroup[]; singles: TopologyNodeType[] } {
  const byKind = new Map<string, TopologyNodeType[]>()

  for (const node of nodes) {
    const kind = node.kind
    if (!byKind.has(kind)) {
      byKind.set(kind, [])
    }
    byKind.get(kind)!.push(node)
  }

  const groups: NodeGroup[] = []
  const singles: TopologyNodeType[] = []

  for (const [kind, kindNodes] of byKind) {
    if (kindNodes.length >= GROUP_THRESHOLD) {
      groups.push({
        kind,
        nodes: kindNodes,
        groupId: `group-${kind}`,
      })
    } else {
      singles.push(...kindNodes)
    }
  }

  return { groups, singles }
}

const STROKES: Record<EdgeTone, string> = {
  closed: 'var(--color-destructive)',
  limited: 'var(--color-status-warning)',
  allowed: 'var(--color-status-success)',
}

/** The colour of an edge by what the NetworkPolicies say about it. */
function strokeOf(edge: DrawnEdge): string | undefined {
  return edge.note && STROKES[edge.note.tone]
}

/**
 * Apply dagre layout with grouping
 */
function applyLayoutWithGroups(nodes: TopologyNodeType[], edges: TopologyEdgeType[]): LayoutResult {
  const { groups, singles } = groupNodes(nodes)
  const { groupEdges, nodeEdges } = drawnEdges(
    edges, new Map(groups.flatMap((group) => group.nodes.map((node) => [node.id, group.groupId]))))
  const hasNotes = [...groupEdges, ...nodeEdges].some((edge) => edge.note)

  const g = new dagre.graphlib.Graph()
  g.setGraph({
    rankdir: 'TB',
    nodesep: hasNotes ? 100 : 50, // notes stand on the edges
    ranksep: hasNotes ? 140 : 80,
    marginx: 20,
    marginy: 20,
  })
  g.setDefaultEdgeLabel(() => ({}))

  // Add group nodes to dagre
  for (const group of groups) {
    const dims = getGroupDimensions(group.nodes.length)
    g.setNode(group.groupId, { width: dims.width, height: dims.height })
  }

  // Add single nodes to dagre
  for (const node of singles) {
    g.setNode(node.id, { width: NODE_WIDTH, height: NODE_HEIGHT })
  }

  // Helper to get rank (handles group-* ids)
  const getRank = (id: string): number => {
    if (id.startsWith('group-')) {
      return getNodeRank(id.replace('group-', '') + '/x/x') // Kind/ns/name format
    }
    return getNodeRank(id)
  }

  // Add group edges to dagre
  for (const edge of groupEdges) {
    const sourceRank = getRank(edge.source)
    const targetRank = getRank(edge.target)
    const rankDiff = Math.abs(targetRank - sourceRank)
    g.setEdge(edge.source, edge.target, { minlen: Math.max(1, rankDiff) })
  }

  // Add individual node edges to dagre
  for (const edge of nodeEdges) {
    const sourceRank = getNodeRank(edge.source)
    const targetRank = getNodeRank(edge.target)
    const rankDiff = Math.abs(targetRank - sourceRank)
    g.setEdge(edge.source, edge.target, { minlen: Math.max(1, rankDiff) })
  }

  // Run layout
  dagre.layout(g)

  // Build Vue Flow nodes
  const flowNodes: Node[] = []

  // Add group nodes
  for (const group of groups) {
    const pos = g.node(group.groupId)
    const dims = getGroupDimensions(group.nodes.length)
    flowNodes.push({
      id: group.groupId,
      type: 'group',
      position: {
        x: pos.x - dims.width / 2,
        y: pos.y - dims.height / 2,
      },
      data: {
        kind: group.kind,
        nodes: group.nodes,
        gridCols: getGridCols(group.nodes.length),
        _selection: props.selection,
      },
    })
  }

  // Add single nodes
  for (const node of singles) {
    const pos = g.node(node.id)
    flowNodes.push({
      id: node.id,
      type: 'topology',
      position: {
        x: pos.x - NODE_WIDTH / 2,
        y: pos.y - NODE_HEIGHT / 2,
      },
      data: { ...node, _selection: props.selection },
    })
  }

  // Build Vue Flow edges from both group and node edges
  const allEdges = [...groupEdges, ...nodeEdges]
  const places = notePlaces(allEdges)
  const flowEdges: Edge[] = allEdges.map(edge => ({
    id: edge.id,
    source: edge.source,
    target: edge.target,
    type: 'topology',
    data: { note: edge.note, place: places.get(edge.id) },
    // The dashes run where traffic does
    animated: (edge.relation === 'SELECTS' || edge.relation === 'ROUTES') && edge.note?.tone !== 'closed',
    style: {
      stroke: strokeOf(edge),
      strokeWidth: edge.note?.tone === 'closed' ? 3 : edge.style === 'SOLID' || edge.note ? 2 : 1,
      strokeDasharray: edge.style === 'DASHED' ? '5,5' : undefined,
    },
  }))

  return { nodes: flowNodes, edges: flowEdges }
}

// Computed layout result
const layoutResult = computed(() => {
  if (!props.graph) return { nodes: [], edges: [] }
  return applyLayoutWithGroups(props.graph.nodes, props.graph.edges)
})

/** The options panel with its margins; the graph is fitted beside it, not under */
const PANEL_WIDTH = 272
/** On a narrower canvas the graph needs the whole of it */
const ROOM_FOR_PANEL = 800

const flow = shallowRef<VueFlowStore>()
const fitting = computed<FitViewParams>(() => ({
  padding: {
    x: '5%',
    y: '5%',
    right: topologyPanelOpen.value && (flow.value?.dimensions.value.width ?? 0) >= ROOM_FOR_PANEL ? `${PANEL_WIDTH}px` : '5%',
  },
}))

/**
 * The first fit is made once there are both the flow and the sizes of its nodes,
 * which come in either order. After that the view is the user's.
 */
const sized = ref(false)
const stop = watch([flow, sized], () => {
  if (!flow.value || !sized.value) return
  void flow.value.fitView(fitting.value)
  stop()
})

// Handle node click (single node)
function onNodeClick(event: NodeMouseEvent): void {
  // Don't emit for group nodes
  if (event.node.id.startsWith('group-')) return
  emit('node-click', event.node.id)
}

// Handle child click from group node
function onChildClick(nodeId: string): void {
  emit('node-click', nodeId)
}
</script>

<template>
  <div class="topology-canvas w-full h-full">
    <VueFlow
      :nodes="layoutResult.nodes"
      :edges="layoutResult.edges"
      :fit-view-on-init="true"
      :min-zoom="0.1"
      :nodes-draggable="true"
      :nodes-connectable="false"
      :elements-selectable="true"
      @init="flow = $event"
      @nodes-initialized="sized = true"
      @node-click="onNodeClick"
    >
      <!-- Custom node types -->
      <template #node-topology="nodeProps">
        <TopologyNodeComponent v-bind="nodeProps" />
      </template>

      <template #node-group="nodeProps">
        <GroupNode v-bind="nodeProps" @child-click="onChildClick" />
      </template>

      <template #edge-topology="edgeProps">
        <TopologyEdge v-bind="edgeProps" />
      </template>

      <!-- Background grid -->
      <Background />

      <!-- Controls (zoom, fit) -->
      <Controls :fit-view-params="fitting" />

      <!-- Mini map -->
      <MiniMap class="!bg-muted/50" />
    </VueFlow>
  </div>
</template>

<style>
.topology-canvas .vue-flow__node {
  cursor: pointer;
}

.topology-canvas .vue-flow__node.selected {
  outline: 2px solid var(--color-primary);
  outline-offset: 2px;
}
</style>
