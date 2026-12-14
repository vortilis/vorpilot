/**
 * Unit tests for yamlValidation module.
 */
import { describe, test, expect } from 'vitest'
import {
  splitMultiDocYaml,
  extractResourceIdentity,
  validateYamlSyntax,
  classifyDocuments,
  generateMonacoMarkers,
  type ResourceIdentity,
  type ParsedDocument,
  type YamlParseError,
} from './yamlValidation'

describe('splitMultiDocYaml', () => {
  test('handles single document', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test`

    const result = splitMultiDocYaml(content)

    expect(result).toHaveLength(1)
    expect(result[0].startLine).toBe(1)
    expect(result[0].endLine).toBe(4)
    expect(result[0].content).toContain('apiVersion: v1')
  })

  test('splits multi-doc correctly', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: first
---
apiVersion: v1
kind: Secret
metadata:
  name: second`

    const result = splitMultiDocYaml(content)

    expect(result).toHaveLength(2)
    expect(result[0].content).toContain('name: first')
    expect(result[1].content).toContain('name: second')
  })

  test.each([
    ['trailing spaces', '---   '],
    ['a comment', '--- # the second one'],
    ['a comment without a space', '---# x'],
    ['CRLF', '---\r'],
  ])('a separator with %s splits as kubectl does', (_label, separator) => {
    const result = splitMultiDocYaml(`kind: ConfigMap\n${separator}\nkind: Secret`)
    expect(result.map((d) => d.content.trimEnd())).toEqual(['kind: ConfigMap', 'kind: Secret'])
  })

  test('text after a separator is not a separator', () => {
    expect(splitMultiDocYaml('kind: ConfigMap\n--- x\nkind: Secret')).toHaveLength(1)
  })

  test('tracks line numbers correctly', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: first
---
apiVersion: v1
kind: Secret
metadata:
  name: second`

    const result = splitMultiDocYaml(content)

    expect(result[0].startLine).toBe(1)
    expect(result[0].endLine).toBe(4)
    expect(result[1].startLine).toBe(6)
    expect(result[1].endLine).toBe(9)
  })

  test('handles leading separator', () => {
    const content = `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: test`

    const result = splitMultiDocYaml(content)

    expect(result).toHaveLength(1)
    expect(result[0].startLine).toBe(2)
    expect(result[0].content).toContain('apiVersion: v1')
  })

  test('handles empty content', () => {
    const result = splitMultiDocYaml('')
    expect(result).toHaveLength(1)
    expect(result[0].content).toBe('')
  })
})

describe('extractResourceIdentity', () => {
  test('extracts identity from valid object', () => {
    const doc = {
      apiVersion: 'v1',
      kind: 'ConfigMap',
      metadata: {
        name: 'test-cm',
        namespace: 'default',
      },
    }

    const identity = extractResourceIdentity(doc)

    expect(identity).toEqual({
      apiVersion: 'v1',
      kind: 'ConfigMap',
      namespace: 'default',
      name: 'test-cm',
    })
  })

  test('returns null for missing apiVersion', () => {
    const doc = {
      kind: 'ConfigMap',
      metadata: { name: 'test' },
    }

    expect(extractResourceIdentity(doc)).toBeNull()
  })

  test('returns null for missing kind', () => {
    const doc = {
      apiVersion: 'v1',
      metadata: { name: 'test' },
    }

    expect(extractResourceIdentity(doc)).toBeNull()
  })

  test('returns null for missing name', () => {
    const doc = {
      apiVersion: 'v1',
      kind: 'ConfigMap',
      metadata: {},
    }

    expect(extractResourceIdentity(doc)).toBeNull()
  })

  test('handles cluster-scoped resources (no namespace)', () => {
    const doc = {
      apiVersion: 'v1',
      kind: 'Namespace',
      metadata: {
        name: 'test-ns',
      },
    }

    const identity = extractResourceIdentity(doc)

    expect(identity).toEqual({
      apiVersion: 'v1',
      kind: 'Namespace',
      namespace: '',
      name: 'test-ns',
    })
  })

  test('returns null for null input', () => {
    expect(extractResourceIdentity(null)).toBeNull()
  })

  test('returns null for non-object input', () => {
    expect(extractResourceIdentity('string')).toBeNull()
    expect(extractResourceIdentity(123)).toBeNull()
  })
})

describe('validateYamlSyntax', () => {
  test('returns valid for correct YAML', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test
data:
  key: value`

    const result = validateYamlSyntax(content)

    expect(result.valid).toBe(true)
    expect(result.errors).toHaveLength(0)
    expect(result.documents).toHaveLength(1)
    expect(result.documents[0].identity).toEqual({
      apiVersion: 'v1',
      kind: 'ConfigMap',
      namespace: '',
      name: 'test',
    })
  })

  test('returns errors with location for invalid YAML', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test
  invalid yaml here`

    const result = validateYamlSyntax(content)

    expect(result.valid).toBe(false)
    expect(result.errors).toHaveLength(1)
    expect(result.errors[0].line).toBeGreaterThan(0)
    expect(result.errors[0].column).toBeGreaterThan(0)
    expect(result.errors[0].documentIndex).toBe(0)
  })

  test('validates multi-doc YAML', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: first
---
apiVersion: v1
kind: Secret
metadata:
  name: second`

    const result = validateYamlSyntax(content)

    expect(result.valid).toBe(true)
    expect(result.documents).toHaveLength(2)
    expect(result.documents[0].identity?.name).toBe('first')
    expect(result.documents[1].identity?.name).toBe('second')
  })

  test('reports error in specific document', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: first
---
invalid: [yaml`

    const result = validateYamlSyntax(content)

    expect(result.valid).toBe(false)
    expect(result.errors).toHaveLength(1)
    expect(result.errors[0].documentIndex).toBe(1)
    // First doc should still be parsed
    expect(result.documents[0].identity?.name).toBe('first')
  })

  test('handles empty documents', () => {
    const content = `apiVersion: v1
kind: ConfigMap
metadata:
  name: test
---
`

    const result = validateYamlSyntax(content)

    expect(result.valid).toBe(true)
    expect(result.documents).toHaveLength(2)
    expect(result.documents[1].identity).toBeNull()
  })
})

describe('classifyDocuments', () => {
  const originalIdentity: ResourceIdentity = {
    apiVersion: 'v1',
    kind: 'ConfigMap',
    namespace: 'default',
    name: 'test-cm',
  }

  const createParsedDoc = (
    index: number,
    identity: ResourceIdentity | null
  ): ParsedDocument => ({
    index,
    startLine: 1,
    endLine: 10,
    content: 'test',
    identity,
  })

  test('classifies same identity as EDIT', () => {
    const docs = [createParsedDoc(0, originalIdentity)]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('EDIT')
    expect(result.editCount).toBe(1)
    expect(result.createCount).toBe(0)
    expect(result.hasIdentityChanges).toBe(false)
    expect(result.hasNewResources).toBe(false)
  })

  test('classifies different identity as IDENTITY_CHANGED', () => {
    const changedIdentity: ResourceIdentity = {
      ...originalIdentity,
      name: 'different-name',
    }
    const docs = [createParsedDoc(0, changedIdentity)]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('IDENTITY_CHANGED')
    expect(result.documents[0].originalIdentity).toEqual(originalIdentity)
    expect(result.hasIdentityChanges).toBe(true)
    expect(result.editCount).toBe(0)
    expect(result.createCount).toBe(1)
  })

  test('classifies additional docs as CREATE', () => {
    const secondIdentity: ResourceIdentity = {
      apiVersion: 'v1',
      kind: 'Secret',
      namespace: 'default',
      name: 'new-secret',
    }
    const docs = [
      createParsedDoc(0, originalIdentity),
      createParsedDoc(1, secondIdentity),
    ]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('EDIT')
    expect(result.documents[1].action).toBe('CREATE')
    expect(result.editCount).toBe(1)
    expect(result.createCount).toBe(1)
    expect(result.hasNewResources).toBe(true)
  })

  test('handles docs with null identity', () => {
    const docs = [createParsedDoc(0, null)]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('CREATE')
  })

  test('detects namespace change as identity change', () => {
    const changedIdentity: ResourceIdentity = {
      ...originalIdentity,
      namespace: 'other-ns',
    }
    const docs = [createParsedDoc(0, changedIdentity)]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('IDENTITY_CHANGED')
    expect(result.hasIdentityChanges).toBe(true)
  })

  test('detects kind change as identity change', () => {
    const changedIdentity: ResourceIdentity = {
      ...originalIdentity,
      kind: 'Secret',
    }
    const docs = [createParsedDoc(0, changedIdentity)]

    const result = classifyDocuments(docs, originalIdentity)

    expect(result.documents[0].action).toBe('IDENTITY_CHANGED')
    expect(result.hasIdentityChanges).toBe(true)
  })
})

describe('generateMonacoMarkers', () => {
  test('converts errors to Monaco markers', () => {
    const errors = [
      { message: 'Error 1', line: 5, column: 3, endLine: 5, endColumn: 10, documentIndex: 0 },
      { message: 'Error 2', line: 10, column: 1, endLine: 10, endColumn: 5, documentIndex: 1 },
    ]

    const markers = generateMonacoMarkers(errors)

    expect(markers).toHaveLength(2)
    expect(markers[0]).toEqual({
      startLineNumber: 5,
      startColumn: 3,
      endLineNumber: 5,
      endColumn: 10,
      message: 'Error 1',
      severity: 8,
    })
    expect(markers[1].startLineNumber).toBe(10)
    expect(markers[1].endLineNumber).toBe(10)
    expect(markers[1].severity).toBe(8) // monaco.MarkerSeverity.Error
  })

  test('converts warnings to Monaco markers with severity 4', () => {
    const errors: YamlParseError[] = []
    const warnings = [
      { message: 'Warning 1', line: 3, column: 1, endLine: 3, endColumn: 8, documentIndex: 0 },
    ]

    const markers = generateMonacoMarkers(errors, warnings)

    expect(markers).toHaveLength(1)
    expect(markers[0]).toEqual({
      startLineNumber: 3,
      startColumn: 1,
      endLineNumber: 3,
      endColumn: 8,
      message: 'Warning 1',
      severity: 4, // monaco.MarkerSeverity.Warning
    })
  })

  test('returns empty array for no errors', () => {
    const markers = generateMonacoMarkers([])
    expect(markers).toHaveLength(0)
  })
})
