// ingress_test.go provides unit tests for buildIngressStructuredData().
//
// Tests cover all StructuredData fields: addresses, backends, hasTLS.
// Existing Ingress cell-extraction tests remain in networking_test.go.
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIngressExtractor_buildIngressStructuredData(t *testing.T) {
	e := NewIngressExtractor()
	now := time.Now()

	t.Run("full ingress with rules + TLS + LB", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name":              "test-ingress",
				"creationTimestamp": now.Format(time.RFC3339),
				"labels": map[string]any{
					"app": "web",
				},
			},
			"spec": map[string]any{
				"tls": []any{
					map[string]any{
						"hosts":      []any{"example.com"},
						"secretName": "tls-secret",
					},
				},
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"path": "/",
									"backend": map[string]any{
										"service": map[string]any{
											"name": "web-svc",
											"port": map[string]any{
												"number": float64(80),
											},
										},
									},
								},
							},
						},
					},
				},
			},
			"status": map[string]any{
				"loadBalancer": map[string]any{
					"ingress": []any{
						map[string]any{"ip": "203.0.113.50"},
					},
				},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)

		// labels preserved
		labels, ok := result.StructuredData["labels"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "web", labels["app"])

		// creationTimestamp preserved
		_, hasTS := result.StructuredData["creationTimestamp"]
		assert.True(t, hasTS)

		// addresses
		addresses, ok := result.StructuredData["addresses"].([]any)
		require.True(t, ok, "addresses should be []any")
		assert.Equal(t, []any{"203.0.113.50"}, addresses)

		// hasTLS
		assert.Equal(t, true, result.StructuredData["hasTLS"])

		// backends
		backends, ok := result.StructuredData["backends"].([]any)
		require.True(t, ok)
		require.Len(t, backends, 1)
		b := backends[0].(map[string]any)
		assert.Equal(t, "example.com", b["host"])
		assert.Equal(t, "web-svc", b["serviceName"])
		assert.Equal(t, "80", b["servicePort"])
	})

	t.Run("no addresses (pending LB)", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name": "pending-ingress",
			},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"path": "/",
									"backend": map[string]any{
										"service": map[string]any{
											"name": "web-svc",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		_, hasAddresses := result.StructuredData["addresses"]
		assert.False(t, hasAddresses, "no addresses key when no LB status")
	})

	t.Run("mixed IP and hostname", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "mixed"},
			"spec":     map[string]any{},
			"status": map[string]any{
				"loadBalancer": map[string]any{
					"ingress": []any{
						map[string]any{"ip": "10.0.0.1"},
						map[string]any{"hostname": "lb.example.com"},
					},
				},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		addresses, ok := result.StructuredData["addresses"].([]any)
		require.True(t, ok)
		assert.Equal(t, []any{"10.0.0.1", "lb.example.com"}, addresses)
	})

	t.Run("defaultBackend only (no rules)", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "default-backend"},
			"spec": map[string]any{
				"defaultBackend": map[string]any{
					"service": map[string]any{
						"name": "fallback-svc",
						"port": map[string]any{"number": float64(8080)},
					},
				},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		backends, ok := result.StructuredData["backends"].([]any)
		require.True(t, ok)
		require.Len(t, backends, 1)
		b := backends[0].(map[string]any)
		assert.Equal(t, "", b["host"])
		assert.Equal(t, "fallback-svc", b["serviceName"])
		assert.Equal(t, "8080", b["servicePort"])
	})

	t.Run("defaultBackend + rules", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "both"},
			"spec": map[string]any{
				"defaultBackend": map[string]any{
					"service": map[string]any{
						"name": "fallback",
						"port": map[string]any{"number": float64(80)},
					},
				},
				"rules": []any{
					map[string]any{
						"host": "app.example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"path": "/api",
									"backend": map[string]any{
										"service": map[string]any{
											"name": "api-svc",
											"port": map[string]any{"number": float64(3000)},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		backends, ok := result.StructuredData["backends"].([]any)
		require.True(t, ok)
		require.Len(t, backends, 2)
		// defaultBackend first
		assert.Equal(t, "fallback", backends[0].(map[string]any)["serviceName"])
		// then rule backend
		assert.Equal(t, "api-svc", backends[1].(map[string]any)["serviceName"])
	})

	t.Run("port by number", func(t *testing.T) {
		port := extractPortAsString(map[string]any{"number": float64(443)})
		assert.Equal(t, "443", port)
	})

	t.Run("port by name", func(t *testing.T) {
		port := extractPortAsString(map[string]any{"name": "http"})
		assert.Equal(t, "http", port)
	})

	t.Run("no port", func(t *testing.T) {
		port := extractPortAsString(map[string]any{})
		assert.Equal(t, "", port)
	})

	t.Run("no TLS", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "no-tls"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		_, hasTLS := result.StructuredData["hasTLS"]
		assert.False(t, hasTLS, "hasTLS should be absent when no TLS")
	})

	t.Run("multiple rules/paths (no defaultBackend)", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "multi"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "a.example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc-a1",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc-a2",
											"port": map[string]any{"number": float64(8080)},
										},
									},
								},
							},
						},
					},
					map[string]any{
						"host": "b.example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc-b1",
											"port": map[string]any{"name": "http"},
										},
									},
								},
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc-b2",
											"port": map[string]any{"name": "grpc"},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		backends, ok := result.StructuredData["backends"].([]any)
		require.True(t, ok)
		assert.Len(t, backends, 4)
	})

	t.Run("empty spec (nil)", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name":              "nil-spec",
				"creationTimestamp": now.Format(time.RFC3339),
				"labels":            map[string]any{"env": "test"},
			},
		}

		result := e.Extract(obj)
		require.NotNil(t, result.StructuredData)
		// base fields present
		_, hasLabels := result.StructuredData["labels"]
		assert.True(t, hasLabels)
		// no resource-specific fields
		_, hasBackends := result.StructuredData["backends"]
		assert.False(t, hasBackends)
		_, hasTLS := result.StructuredData["hasTLS"]
		assert.False(t, hasTLS)
	})

	t.Run("empty spec (empty map)", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{
				"name":              "empty-spec",
				"creationTimestamp": now.Format(time.RFC3339),
			},
			"spec": map[string]any{},
		}

		result := e.Extract(obj)
		// No resource-specific fields
		_, hasBackends := result.StructuredData["backends"]
		assert.False(t, hasBackends)
		_, hasTLS := result.StructuredData["hasTLS"]
		assert.False(t, hasTLS)
		_, hasAddresses := result.StructuredData["addresses"]
		assert.False(t, hasAddresses)
	})

	t.Run("no object metadata", func(t *testing.T) {
		obj := map[string]any{
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "svc",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		// should still have backends even without metadata
		require.NotNil(t, result.StructuredData)
		backends, ok := result.StructuredData["backends"].([]any)
		require.True(t, ok)
		assert.Len(t, backends, 1)
	})

	t.Run("missing service in backend", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "no-svc"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										// no "service" key
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		_, hasBackends := result.StructuredData["backends"]
		assert.False(t, hasBackends, "backend without service should be skipped")
	})

	t.Run("empty service name", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "empty-name"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"backend": map[string]any{
										"service": map[string]any{
											"name": "",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
							},
						},
					},
				},
			},
		}

		result := e.Extract(obj)
		_, hasBackends := result.StructuredData["backends"]
		assert.False(t, hasBackends, "empty service name should be skipped")
	})

	t.Run("rule without http block", func(t *testing.T) {
		obj := map[string]any{
			"metadata": map[string]any{"name": "no-http"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						// no "http" key
					},
				},
			},
		}

		result := e.Extract(obj)
		_, hasBackends := result.StructuredData["backends"]
		assert.False(t, hasBackends, "rule without http should produce no backends")
	})
}
