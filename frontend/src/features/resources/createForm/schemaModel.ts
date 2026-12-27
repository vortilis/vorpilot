/**
 * schemaModel.ts — the OpenAPI schema of a kind, read as form nodes. Pure functions, no Vue.
 *
 * Scout sends the kind schema and a dictionary of the components it reaches
 * (GetResourceSchema): references are resolved here, lazily, one node at a time
 * as the form opens it, so a recursive schema (JSONSchemaProps) costs nothing
 * until someone walks into it. A component already on the current path is a
 * cycle: that node is left to YAML.
 *
 * Every schema becomes one of these nodes:
 *   - scalar: string, enum, integer, number, boolean, int-or-string, Quantity;
 *   - map / list of scalars (labels-like maps, string lists);
 *   - object with properties (a sub-form) and list of such objects;
 *   - free: what a form cannot edit — preserve-unknown-fields, embedded
 *     resources, no schema, maps of objects, oneOf/anyOf (other than
 *     int-or-string and Quantity), allOf of several schemas, property names a
 *     field path cannot carry ('.', '[', ']'), and anything deeper than
 *     MAX_DEPTH. Those are set in YAML.
 *
 * Nested ObjectMeta (template.metadata, volumeClaimTemplates[].metadata) is a
 * trimmed sub-form: labels and annotations, plus name in list items. The root
 * metadata is not part of this model: the form's own fields above it set it.
 */

export type JsonSchema = Record<string, unknown>

/** What GetResourceSchema returns, parsed. */
export interface SchemaSource {
  schema: JsonSchema
  definitions: Record<string, JsonSchema>
}

export type ScalarType = 'string' | 'integer' | 'number' | 'boolean' | 'intOrString' | 'quantity'

/** Object nodes deeper than this are left to YAML. */
export const MAX_DEPTH = 8

const REF_PREFIX = '#/components/schemas/'
const OBJECT_META = 'io.k8s.apimachinery.pkg.apis.meta.v1.ObjectMeta'
const QUANTITY = 'io.k8s.apimachinery.pkg.api.resource.Quantity'
/** Root properties the form's own fields set, or the form never does. */
const ROOT_EXCLUDED = new Set(['apiVersion', 'kind', 'metadata', 'status'])
/** A property name a Kubernetes field path cannot carry. */
const UNSAFE_NAME = /[.[\]]/

interface NodeBase {
  description?: string
}

export interface ScalarNode extends NodeBase {
  kind: 'scalar'
  type: ScalarType
  enum?: string[]
  default?: string
  min?: number
  max?: number
  /** format: password — masked in the preview. */
  secret?: boolean
}

export interface MapNode extends NodeBase {
  kind: 'map'
  valueType: ScalarType
}

export interface ListNode extends NodeBase {
  kind: 'list'
  itemType: ScalarType
}

export interface ObjectNode extends NodeBase {
  kind: 'object'
  /** Editable property names in schema order (trimmed for ObjectMeta). */
  properties: string[]
  required: string[]
  /** Raw property schemas; resolved one by one by propertyNode. */
  schemas: Record<string, JsonSchema>
  /** Component names on the path to this node (cycle guard). */
  refPath: string[]
  depth: number
  /** An element of a list of objects (its ObjectMeta may carry a name). */
  isItem: boolean
}

export interface ArrayNode extends NodeBase {
  kind: 'array'
  item: ObjectNode
}

export type FreeShape = 'object' | 'array' | 'value'

export interface FreeNode extends NodeBase {
  kind: 'free'
  /** The YAML placeholder a required free node gets. */
  shape: FreeShape
}

export type SchemaNode = ScalarNode | MapNode | ListNode | ObjectNode | ArrayNode | FreeNode

/** Parses the two JSON texts of GetResourceSchema; null when they are not objects. */
export function parseSchemaSource(schemaJson: string, definitionsJson: string): SchemaSource | null {
  try {
    const schema: unknown = JSON.parse(schemaJson)
    const definitions: unknown = JSON.parse(definitionsJson || '{}')
    if (!isObject(schema) || !isObject(definitions)) return null
    return { schema, definitions: definitions as Record<string, JsonSchema> }
  } catch {
    return null
  }
}

/**
 * The root of the form: the kind's own properties without apiVersion, kind,
 * metadata and status. null when nothing is left to edit (the short form stays
 * as it is).
 *
 * spec counts as required when the root requires it or when it carries
 * required fields of its own (DeploymentSpec needs selector and template):
 * built-in kinds never list spec as required, yet a Deployment without one is
 * refused. An optional spec without a schema (preserve-unknown) stays optional
 * — it is shown as a hint, never forced into the manifest.
 */
export function rootNode(source: SchemaSource): ObjectNode | null {
  const node = classify(source, source.schema, [], 0, false)
  if (node.kind !== 'object') return null
  const properties = node.properties.filter(name => !ROOT_EXCLUDED.has(name))
  if (properties.length === 0) return null
  const root: ObjectNode = { ...node, properties, required: node.required.filter(name => !ROOT_EXCLUDED.has(name)) }
  if (properties.includes('spec') && !root.required.includes('spec')) {
    const spec = propertyNode(source, root, 'spec')
    if (spec.kind === 'object' && spec.required.length > 0) root.required = [...root.required, 'spec']
  }
  return root
}

/** The node of one property of an object node. */
export function propertyNode(source: SchemaSource, parent: ObjectNode, name: string): SchemaNode {
  const schema = parent.schemas[name]
  if (!schema || UNSAFE_NAME.test(name)) return { kind: 'free', shape: shapeOf(schema), description: describe(schema) }
  return classify(source, schema, parent.refPath, parent.depth + 1, false, parent.isItem)
}

/**
 * Turns one schema into a node. depth counts object levels from the root;
 * isItem marks the element schema of a list of objects; inItem marks a
 * property of such an element (its ObjectMeta may carry a name).
 */
export function classify(
  source: SchemaSource, raw: JsonSchema, refPath: string[], depth: number, isItem: boolean, inItem = false,
): SchemaNode {
  const resolved = resolveRefs(source, raw, refPath)
  if (!resolved) return { kind: 'free', shape: shapeOf(raw), description: describe(raw) }
  const { schema, path, component } = resolved
  const description = describe(schema)

  if (schema['x-kubernetes-preserve-unknown-fields'] === true || schema['x-kubernetes-embedded-resource'] === true) {
    return { kind: 'free', shape: shapeOf(schema), description }
  }
  const scalar = scalarType(schema, component)
  if (scalar) return scalarNode(schema, scalar, description)
  if (schema.oneOf !== undefined || schema.anyOf !== undefined || schema.allOf !== undefined) {
    return { kind: 'free', shape: shapeOf(schema), description }
  }

  const type = schema.type
  if (type === 'array') return arrayNode(source, schema, path, depth, description)
  if (type === 'object' || (type === undefined && isObject(schema.properties))) {
    return objectNode(source, schema, path, depth, { isItem, inItem }, component, description)
  }
  return { kind: 'free', shape: shapeOf(schema), description }
}

interface Resolved {
  schema: JsonSchema
  path: string[]
  /** The last component the schema came from (ObjectMeta and Quantity are known by name). */
  component?: string
}

/**
 * Follows $ref (repeatedly) with the node's own keys over the component's.
 * null: a missing component or a cycle.
 */
function resolveRefs(source: SchemaSource, raw: JsonSchema, refPath: string[]): Resolved | null {
  let schema = raw
  let path = refPath
  let component: string | undefined
  for (;;) {
    const ref = schema.$ref
    if (typeof ref !== 'string') return { schema, path, component }
    if (!ref.startsWith(REF_PREFIX)) return null
    const name = ref.slice(REF_PREFIX.length).replace(/~1/g, '/').replace(/~0/g, '~')
    const target = source.definitions[name]
    if (!target || path.includes(name)) return null
    const { $ref: _ref, ...own } = schema
    schema = { ...target, ...own }
    path = [...path, name]
    component = name
  }
}

function scalarType(schema: JsonSchema, component?: string): ScalarType | null {
  if (schema['x-kubernetes-int-or-string'] === true || schema.format === 'int-or-string') return 'intOrString'
  if (component === QUANTITY || isStringOrNumberOneOf(schema.oneOf)) return 'quantity'
  if (schema.oneOf !== undefined || schema.anyOf !== undefined || schema.allOf !== undefined) return null
  switch (schema.type) {
    case 'string':
    case 'integer':
    case 'number':
    case 'boolean':
      return schema.type
    default:
      return null
  }
}

/** Quantity of built-in kinds: oneOf [{type: string}, {type: number}]. */
function isStringOrNumberOneOf(oneOf: unknown): boolean {
  if (!Array.isArray(oneOf) || oneOf.length !== 2) return false
  const types = oneOf.map(entry => (isObject(entry) ? entry.type : undefined)).sort()
  return types[0] === 'number' && types[1] === 'string'
}

function scalarNode(schema: JsonSchema, type: ScalarType, description?: string): ScalarNode {
  const node: ScalarNode = { kind: 'scalar', type, description }
  if (type === 'string' && Array.isArray(schema.enum)) {
    const values = schema.enum.filter((v): v is string => typeof v === 'string')
    if (values.length > 0) node.enum = values
  }
  const fallback = schema.default
  // Only scalar defaults; "" says nothing.
  if ((typeof fallback === 'string' && fallback !== '') || typeof fallback === 'number' || typeof fallback === 'boolean') {
    node.default = String(fallback)
  }
  if (typeof schema.minimum === 'number') node.min = schema.minimum
  if (typeof schema.maximum === 'number') node.max = schema.maximum
  if (schema.format === 'password') node.secret = true
  return node
}

function arrayNode(source: SchemaSource, schema: JsonSchema, path: string[], depth: number, description?: string): SchemaNode {
  const items = isObject(schema.items) ? schema.items : null
  if (!items) return { kind: 'free', shape: 'array', description }
  const item = classify(source, items, path, depth, true)
  if (item.kind === 'scalar') return { kind: 'list', itemType: item.type, description }
  if (item.kind === 'object') return { kind: 'array', item, description }
  return { kind: 'free', shape: 'array', description }
}

function objectNode(
  source: SchemaSource, schema: JsonSchema, path: string[], depth: number,
  { isItem, inItem }: { isItem: boolean; inItem: boolean },
  component: string | undefined, description?: string,
): SchemaNode {
  if (depth > MAX_DEPTH) return { kind: 'free', shape: 'object', description }
  const properties = isObject(schema.properties) ? (schema.properties as Record<string, JsonSchema>) : null
  if (!properties || Object.keys(properties).length === 0) {
    const values = schema.additionalProperties
    if (isObject(values)) {
      const value = classify(source, values, path, depth, false)
      if (value.kind === 'scalar') return { kind: 'map', valueType: value.type, description }
    }
    return { kind: 'free', shape: 'object', description }
  }
  const required = Array.isArray(schema.required) ? schema.required.filter((r): r is string => typeof r === 'string') : []
  let names = Object.keys(properties)
  if (component === OBJECT_META) {
    // Nested metadata: what a template or a list item may set.
    const allowed = inItem ? ['name', 'labels', 'annotations'] : ['labels', 'annotations']
    names = allowed.filter(name => name in properties)
  }
  return {
    kind: 'object', description, properties: names, required: required.filter(name => names.includes(name)),
    schemas: properties, refPath: path, depth, isItem,
  }
}

/** The placeholder shape of a free node: [] for arrays, {} unless a scalar type says otherwise. */
function shapeOf(schema: JsonSchema | undefined): FreeShape {
  if (schema?.type === 'array') return 'array'
  if (schema?.type === undefined || schema.type === 'object') return 'object'
  return 'value'
}

function describe(schema: JsonSchema | undefined): string | undefined {
  return typeof schema?.description === 'string' && schema.description !== '' ? schema.description : undefined
}

function isObject(value: unknown): value is JsonSchema {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** Plural endings English rules get wrong, by the end of a field name (hostAliases → hostAlias). */
const IRREGULAR_PLURALS: [string, string][] = [
  ['aliases', 'alias'], ['statuses', 'status'], ['indices', 'index'], ['series', 'series'], ['species', 'species'],
]

/**
 * The label of one element of a list field: "containers" → "container",
 * "policies" → "policy", "addresses" → "address", "hostAliases" → "hostAlias".
 * Short names ("tls") and names that are not plurals stay as they are.
 */
export function singular(name: string): string {
  const lower = name.toLowerCase()
  for (const [plural, one] of IRREGULAR_PLURALS) {
    if (!lower.endsWith(plural)) continue
    const tail = name.slice(-plural.length)
    const replaced = tail[0] === tail[0].toUpperCase() ? one[0].toUpperCase() + one.slice(1) : one
    return name.slice(0, -plural.length) + replaced
  }
  if (name.length <= 3) return name
  if (name.endsWith('ies')) return `${name.slice(0, -3)}y`
  if (name.endsWith('sses')) return name.slice(0, -2)
  if (name.endsWith('s') && !name.endsWith('ss')) return name.slice(0, -1)
  return name
}
