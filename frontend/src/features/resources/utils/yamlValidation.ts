/**
 * yamlValidation.ts — YAML validation utilities for YamlEditor.
 *
 * Provides:
 * - YAML syntax validation with line/column error positions
 * - Multi-document YAML splitting and parsing
 * - Resource identity extraction (apiVersion/kind/namespace/name)
 * - Document classification (EDIT/CREATE/IDENTITY_CHANGED)
 * - Monaco editor marker generation
 *
 * NOTE: Current validation uses js-yaml which only validates YAML syntax,
 * NOT Kubernetes manifest structure. This means syntactically valid YAML
 * like `foo: bar` will pass validation even though it's not a valid K8s manifest.
 *
 * TODO: Consider alternatives for K8s-aware validation:
 * - kubernetes-json-schema + ajv: JSON Schema validation for K8s resources
 * - @kubernetes/client-node: Official K8s client with OpenAPI validation
 * - monaco-yaml with K8s schemas: IDE-level validation with autocomplete
 * - kubeconform: CLI tool (would need WASM or backend integration)
 */
import { parseDocument } from 'yaml'

// ============================================================
// Types
// ============================================================

/** Resource identity for classification */
export interface ResourceIdentity {
  apiVersion: string
  kind: string
  namespace: string // empty for cluster-scoped
  name: string
}

/** YAML parse error with location range */
export interface YamlParseError {
  message: string
  line: number      // 1-based start line
  column: number    // 1-based start column
  endLine: number   // 1-based end line
  endColumn: number // 1-based end column
  documentIndex: number
}

/** YAML warning (non-fatal) with location range */
export interface YamlWarning {
  message: string
  line: number
  column: number
  endLine: number
  endColumn: number
  documentIndex: number
}

/** Parsed document with identity */
export interface ParsedDocument {
  index: number
  startLine: number // 1-based
  endLine: number // 1-based
  content: string
  identity: ResourceIdentity | null
  parseError?: YamlParseError
}

/** Validation result */
export interface ValidationResult {
  valid: boolean
  errors: YamlParseError[]
  warnings: YamlWarning[]
  documents: ParsedDocument[]
}

/** Document action classification */
export type DocumentAction = 'EDIT' | 'CREATE' | 'IDENTITY_CHANGED'

/** Classified document with action */
export interface ClassifiedDocument extends ParsedDocument {
  action: DocumentAction
  originalIdentity?: ResourceIdentity
}

/** Classification result */
export interface ClassificationResult {
  documents: ClassifiedDocument[]
  hasIdentityChanges: boolean
  hasNewResources: boolean
  editCount: number
  createCount: number
}

/** Monaco marker for setModelMarkers (avoids importing heavy monaco-editor) */
export interface MonacoMarker {
  startLineNumber: number
  startColumn: number
  endLineNumber: number
  endColumn: number
  message: string
  severity: 4 | 8 // Warning = 4, Error = 8
}

// ============================================================
// Core Functions
// ============================================================

/**
 * A document separator as kubectl (and Scout) reads one: `---` at the start
 * of the line, then only spaces or a comment. `--- x` is not one — Scout
 * refuses it, and here it stays in its document for the parser to flag.
 */
const DOCUMENT_SEPARATOR_RE = /^---\s*(#.*)?$/

/**
 * Split multi-doc YAML by '---' separator.
 * Tracks line numbers for Monaco markers.
 */
export function splitMultiDocYaml(
  content: string
): Array<{ content: string; startLine: number; endLine: number }> {
  const lines = content.split('\n')
  const documents: Array<{ content: string; startLine: number; endLine: number }> = []

  let currentDocLines: string[] = []
  let currentStartLine = 1

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const lineNumber = i + 1

    // Document separator; trimEnd drops a CR left by CRLF line ends
    if (DOCUMENT_SEPARATOR_RE.test(line.trimEnd())) {
      // If we have accumulated content, save it as a document
      if (currentDocLines.length > 0) {
        documents.push({
          content: currentDocLines.join('\n'),
          startLine: currentStartLine,
          endLine: lineNumber - 1,
        })
      }
      // Start new document after the separator
      currentDocLines = []
      currentStartLine = lineNumber + 1
    } else {
      currentDocLines.push(line)
    }
  }

  // Don't forget the last document
  if (currentDocLines.length > 0) {
    documents.push({
      content: currentDocLines.join('\n'),
      startLine: currentStartLine,
      endLine: lines.length,
    })
  }

  // Handle edge case: empty content or only separators
  if (documents.length === 0) {
    documents.push({
      content: '',
      startLine: 1,
      endLine: 1,
    })
  }

  return documents
}

/**
 * Extract resource identity from parsed YAML object.
 */
export function extractResourceIdentity(doc: unknown): ResourceIdentity | null {
  if (!doc || typeof doc !== 'object') {
    return null
  }

  const obj = doc as Record<string, unknown>
  const apiVersion = obj.apiVersion
  const kind = obj.kind
  const metadata = obj.metadata as Record<string, unknown> | undefined
  const name = metadata?.name
  const namespace = metadata?.namespace ?? ''

  if (
    typeof apiVersion !== 'string' ||
    typeof kind !== 'string' ||
    typeof name !== 'string'
  ) {
    return null
  }

  return {
    apiVersion,
    kind,
    namespace: typeof namespace === 'string' ? namespace : '',
    name,
  }
}

/**
 * Validate YAML syntax using 'yaml' library.
 * Returns errors and warnings with line/column ranges.
 */
export function validateYamlSyntax(content: string): ValidationResult {
  const rawDocs = splitMultiDocYaml(content)
  const errors: YamlParseError[] = []
  const warnings: YamlWarning[] = []
  const documents: ParsedDocument[] = []

  for (let i = 0; i < rawDocs.length; i++) {
    const rawDoc = rawDocs[i]

    // Skip empty documents
    if (rawDoc.content.trim() === '') {
      documents.push({
        index: i,
        startLine: rawDoc.startLine,
        endLine: rawDoc.endLine,
        content: rawDoc.content,
        identity: null,
      })
      continue
    }

    // Parse with yaml library
    const doc = parseDocument(rawDoc.content)

    // Collect errors (fatal)
    for (const err of doc.errors) {
      const pos = err.linePos
      errors.push({
        message: err.message,
        line: (pos?.[0]?.line ?? 1) + rawDoc.startLine - 1,
        column: pos?.[0]?.col ?? 1,
        endLine: (pos?.[1]?.line ?? pos?.[0]?.line ?? 1) + rawDoc.startLine - 1,
        endColumn: pos?.[1]?.col ?? (pos?.[0]?.col ?? 1) + 1,
        documentIndex: i,
      })
    }

    // Collect warnings (non-fatal)
    for (const warn of doc.warnings) {
      const pos = warn.linePos
      warnings.push({
        message: warn.message,
        line: (pos?.[0]?.line ?? 1) + rawDoc.startLine - 1,
        column: pos?.[0]?.col ?? 1,
        endLine: (pos?.[1]?.line ?? pos?.[0]?.line ?? 1) + rawDoc.startLine - 1,
        endColumn: pos?.[1]?.col ?? (pos?.[0]?.col ?? 1) + 1,
        documentIndex: i,
      })
    }

    // Extract identity from parsed document
    const parsed = doc.errors.length === 0 ? doc.toJS() : null
    const identity = extractResourceIdentity(parsed)

    documents.push({
      index: i,
      startLine: rawDoc.startLine,
      endLine: rawDoc.endLine,
      content: rawDoc.content,
      identity,
      parseError: errors.find(e => e.documentIndex === i),
    })
  }

  return {
    valid: errors.length === 0,
    errors,
    warnings,
    documents,
  }
}

/**
 * Compare two resource identities for equality.
 */
function identitiesEqual(a: ResourceIdentity, b: ResourceIdentity): boolean {
  return (
    a.apiVersion === b.apiVersion &&
    a.kind === b.kind &&
    a.namespace === b.namespace &&
    a.name === b.name
  )
}

/**
 * Classify documents as EDIT/CREATE/IDENTITY_CHANGED.
 *
 * Logic:
 * - First doc with same identity as original = EDIT
 * - First doc with different identity = IDENTITY_CHANGED (original was modified)
 * - All other docs = CREATE (new resources)
 * - Docs with parseError or null identity = skip classification (will fail on apply)
 */
export function classifyDocuments(
  documents: ParsedDocument[],
  originalIdentity: ResourceIdentity
): ClassificationResult {
  const classified: ClassifiedDocument[] = []
  let editFound = false
  let hasIdentityChanges = false
  let hasNewResources = false
  let editCount = 0
  let createCount = 0

  for (const doc of documents) {
    // Skip documents without identity (parse errors or empty)
    if (!doc.identity) {
      classified.push({
        ...doc,
        action: 'CREATE', // Will fail on apply anyway
      })
      continue
    }

    if (!editFound) {
      // First document with identity
      if (identitiesEqual(doc.identity, originalIdentity)) {
        // Same identity = EDIT
        classified.push({
          ...doc,
          action: 'EDIT',
        })
        editFound = true
        editCount++
      } else {
        // Different identity = IDENTITY_CHANGED
        classified.push({
          ...doc,
          action: 'IDENTITY_CHANGED',
          originalIdentity,
        })
        editFound = true // Mark as found so subsequent docs are CREATE
        hasIdentityChanges = true
        createCount++ // IDENTITY_CHANGED is effectively a create
      }
    } else {
      // All subsequent docs are CREATE
      classified.push({
        ...doc,
        action: 'CREATE',
      })
      hasNewResources = true
      createCount++
    }
  }

  return {
    documents: classified,
    hasIdentityChanges,
    hasNewResources,
    editCount,
    createCount,
  }
}

/**
 * Convert YAML errors to Monaco markers.
 * Returns MonacoMarker[] (compatible with monaco.editor.IMarkerData).
 */
/**
 * Convert YAML errors and warnings to Monaco markers.
 * Errors = severity 8 (red), Warnings = severity 4 (yellow).
 */
export function generateMonacoMarkers(
  errors: YamlParseError[],
  warnings: YamlWarning[] = []
): MonacoMarker[] {
  const errorMarkers: MonacoMarker[] = errors.map((error) => ({
    startLineNumber: error.line,
    startColumn: error.column,
    endLineNumber: error.endLine,
    endColumn: error.endColumn,
    message: error.message,
    severity: 8,
  }))

  const warningMarkers: MonacoMarker[] = warnings.map((warn) => ({
    startLineNumber: warn.line,
    startColumn: warn.column,
    endLineNumber: warn.endLine,
    endColumn: warn.endColumn,
    message: warn.message,
    severity: 4,
  }))

  return [...errorMarkers, ...warningMarkers]
}

// ============================================================
// Namespace Validation (for Deploy Mode)
// ============================================================

/** Warning about namespace issues in deploy mode */
export interface NamespaceWarning {
  documentIndex: number
  kind: string
  name: string
  message: string
}

/**
 * Naive Kind → resourceType conversion.
 * Works for most resources. Edge cases (Ingress, NetworkPolicy) handled by backend.
 */
export function kindToResourceType(kind: string): string {
  const lower = kind.toLowerCase()
  // Handle common irregular plurals
  if (lower.endsWith('s')) return lower + 'es' // ingress → ingresses
  if (lower.endsWith('y')) return lower.slice(0, -1) + 'ies' // networkpolicy → networkpolicies
  return lower + 's' // deployment → deployments
}

/**
 * Validate namespaces for deploy mode.
 * Warns if namespaced resource lacks explicit namespace and "All namespaces" selected.
 *
 * @param documents - Parsed documents from validateYamlSyntax()
 * @param currentNamespace - Current namespace filter (null = "All namespaces")
 * @param isNamespacedFn - Injected function from discoveryStore.isNamespaced()
 */
export function validateNamespaces(
  documents: ParsedDocument[],
  currentNamespace: string | null,
  isNamespacedFn: (resourceType: string) => boolean
): NamespaceWarning[] {
  const warnings: NamespaceWarning[] = []

  for (const doc of documents) {
    if (!doc.identity) continue

    const { kind, namespace: docNs, name } = doc.identity
    const resourceType = kindToResourceType(kind)

    // Skip cluster-scoped resources
    if (!isNamespacedFn(resourceType)) continue

    // Namespaced resource without namespace, and "All namespaces" selected
    if (!docNs && currentNamespace === null) {
      warnings.push({
        documentIndex: doc.index,
        kind,
        name,
        message: `${kind}/${name} has no namespace`,
      })
    }
  }

  return warnings
}
