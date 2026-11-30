// batch_test.go contains tests for batch/ extractors:
// Job, CronJob
package extractors

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Job Tests

func TestNewJobExtractor(t *testing.T) {
	e := NewJobExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 8)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "STATUS", columns[1].Name)
	assert.Equal(t, "COMPLETIONS", columns[2].Name)
	assert.Equal(t, "DURATION", columns[3].Name)
	assert.Equal(t, "AGE", columns[4].Name)
	assert.Equal(t, "CONTAINERS", columns[5].Name)
	assert.Equal(t, "IMAGES", columns[6].Name)
	assert.Equal(t, "SELECTOR", columns[7].Name)

	// Wide columns have priority > 0
	assert.Equal(t, int32(1), columns[5].Priority)
	assert.Equal(t, int32(1), columns[6].Priority)
	assert.Equal(t, int32(1), columns[7].Priority)
}

func TestJobExtractor_Extract_Complete(t *testing.T) {
	e := NewJobExtractor()

	startTime := time.Now().Add(-5 * time.Minute)
	completionTime := time.Now().Add(-1 * time.Minute)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "backup-job",
			"namespace":         "default",
			"creationTimestamp": startTime.Add(-1 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"completions": float64(3),
			"selector": map[string]any{
				"matchLabels": map[string]any{
					"job-name": "backup-job",
				},
			},
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "backup",
							"image": "backup:latest",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"succeeded":      float64(3),
			"startTime":      startTime.Format(time.RFC3339),
			"completionTime": completionTime.Format(time.RFC3339),
			"conditions": []any{
				map[string]any{
					"type":   "Complete",
					"status": "True",
				},
			},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 8)

	assert.Equal(t, "backup-job", result.Cells[0])          // NAME
	assert.Equal(t, "Complete", result.Cells[1])            // STATUS
	assert.Equal(t, "3/3", result.Cells[2])                 // COMPLETIONS
	assert.NotEmpty(t, result.Cells[3])                     // DURATION (approximately 4m)
	assert.NotEmpty(t, result.Cells[4])                     // AGE
	assert.Equal(t, "backup", result.Cells[5])              // CONTAINERS
	assert.Equal(t, "backup:latest", result.Cells[6])       // IMAGES
	assert.Equal(t, "job-name=backup-job", result.Cells[7]) // SELECTOR
}

func TestJobExtractor_Extract_Running(t *testing.T) {
	e := NewJobExtractor()

	startTime := time.Now().Add(-2 * time.Minute)

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "long-running-job",
			"creationTimestamp": time.Now().Add(-3 * time.Minute).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"completions": float64(5),
			"template": map[string]any{
				"spec": map[string]any{
					"containers": []any{
						map[string]any{
							"name":  "worker",
							"image": "worker:v1",
						},
					},
				},
			},
		},
		"status": map[string]any{
			"active":    float64(3),
			"succeeded": float64(2),
			"startTime": startTime.Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Running", result.Cells[1]) // STATUS
	assert.Equal(t, "2/5", result.Cells[2])     // COMPLETIONS
}

func TestJobExtractor_Extract_Failed(t *testing.T) {
	e := NewJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "failed-job",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"completions": float64(1),
		},
		"status": map[string]any{
			"failed":    float64(3),
			"startTime": time.Now().Add(-10 * time.Minute).Format(time.RFC3339),
			"conditions": []any{
				map[string]any{
					"type":   "Failed",
					"status": "True",
					"reason": "BackoffLimitExceeded",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Failed", result.Cells[1]) // STATUS
	assert.Equal(t, "0/1", result.Cells[2])    // COMPLETIONS
}

func TestJobExtractor_Extract_Suspended(t *testing.T) {
	e := NewJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "suspended-job",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"completions": float64(2),
			"suspend":     true,
		},
		"status": map[string]any{
			"succeeded": float64(1),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Suspended", result.Cells[1]) // STATUS
	assert.Equal(t, "1/2", result.Cells[2])       // COMPLETIONS
}

func TestJobExtractor_Extract_Pending(t *testing.T) {
	e := NewJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "pending-job",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"completions": float64(1),
		},
		// No status yet
	}

	result := e.Extract(obj)

	assert.Equal(t, "Pending", result.Cells[1]) // STATUS
	assert.Equal(t, "0/1", result.Cells[2])     // COMPLETIONS
	assert.Equal(t, "<none>", result.Cells[3])  // DURATION
}

func TestJobExtractor_Extract_WorkQueue(t *testing.T) {
	e := NewJobExtractor()

	// Work queue jobs don't specify completions, only parallelism
	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "work-queue-job",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"parallelism": float64(5),
			// No completions field - work queue style
		},
		"status": map[string]any{
			"active":    float64(5),
			"succeeded": float64(0),
			"startTime": time.Now().Add(-1 * time.Minute).Format(time.RFC3339),
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "Running", result.Cells[1]) // STATUS
	assert.Equal(t, "0/1", result.Cells[2])     // Work queue shows 0/1
}

// CronJob Tests

func TestNewCronJobExtractor(t *testing.T) {
	e := NewCronJobExtractor()
	require.NotNil(t, e)

	columns := e.Columns()
	require.Len(t, columns, 10)

	assert.Equal(t, "NAME", columns[0].Name)
	assert.Equal(t, "SCHEDULE", columns[1].Name)
	assert.Equal(t, "TIMEZONE", columns[2].Name)
	assert.Equal(t, "SUSPEND", columns[3].Name)
	assert.Equal(t, "ACTIVE", columns[4].Name)
	assert.Equal(t, "LAST SCHEDULE", columns[5].Name)
	assert.Equal(t, "AGE", columns[6].Name)
	assert.Equal(t, "CONTAINERS", columns[7].Name)
	assert.Equal(t, "IMAGES", columns[8].Name)
	assert.Equal(t, "SELECTOR", columns[9].Name)

	// Wide columns have priority > 0
	assert.Equal(t, int32(1), columns[7].Priority)
	assert.Equal(t, int32(1), columns[8].Priority)
	assert.Equal(t, int32(1), columns[9].Priority)
}

func TestCronJobExtractor_Extract(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "daily-backup",
			"namespace":         "default",
			"creationTimestamp": time.Now().Add(-7 * 24 * time.Hour).Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule": "0 2 * * *",
			"timeZone": "America/New_York",
			"suspend":  false,
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "backup",
									"image": "backup:v2",
								},
							},
						},
					},
				},
			},
		},
		"status": map[string]any{
			"lastScheduleTime": time.Now().Add(-22 * time.Hour).Format(time.RFC3339),
			"active":           []any{},
		},
	}

	result := e.Extract(obj)
	require.Len(t, result.Cells, 10)

	assert.Equal(t, "daily-backup", result.Cells[0])     // NAME
	assert.Equal(t, "0 2 * * *", result.Cells[1])        // SCHEDULE
	assert.Equal(t, "America/New_York", result.Cells[2]) // TIMEZONE
	assert.Equal(t, "False", result.Cells[3])            // SUSPEND
	assert.Equal(t, "0", result.Cells[4])                // ACTIVE
	assert.NotEmpty(t, result.Cells[5])                  // LAST SCHEDULE (approximately 22h)
	assert.NotEmpty(t, result.Cells[6])                  // AGE
	assert.Equal(t, "backup", result.Cells[7])           // CONTAINERS
	assert.Equal(t, "backup:v2", result.Cells[8])        // IMAGES
}

func TestCronJobExtractor_Extract_Suspended(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "suspended-cron",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule": "*/5 * * * *",
			"suspend":  true,
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "ping",
									"image": "busybox",
								},
							},
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "True", result.Cells[3])   // SUSPEND
	assert.Equal(t, "<none>", result.Cells[5]) // LAST SCHEDULE (never run)
}

func TestCronJobExtractor_Extract_WithActiveJobs(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "parallel-cron",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule":          "* * * * *",
			"concurrencyPolicy": "Allow",
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "worker",
									"image": "worker:latest",
								},
							},
						},
					},
				},
			},
		},
		"status": map[string]any{
			"lastScheduleTime": time.Now().Add(-30 * time.Second).Format(time.RFC3339),
			"active": []any{
				map[string]any{
					"name":      "parallel-cron-28567890",
					"namespace": "default",
				},
				map[string]any{
					"name":      "parallel-cron-28567891",
					"namespace": "default",
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "2", result.Cells[4]) // ACTIVE
}

func TestCronJobExtractor_Extract_DefaultTimezone(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "simple-cron",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule": "0 * * * *",
			// No timeZone specified
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "hourly",
									"image": "cron:1.0",
								},
							},
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "*", result.Cells[2]) // TIMEZONE defaults to *
}

func TestCronJobExtractor_Extract_MultipleContainers(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "multi-container-cron",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule": "0 0 * * *",
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "main",
									"image": "app:v1",
								},
								map[string]any{
									"name":  "sidecar",
									"image": "sidecar:v1",
								},
							},
						},
					},
				},
			},
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "main,sidecar", result.Cells[7])      // CONTAINERS
	assert.Equal(t, "app:v1,sidecar:v1", result.Cells[8]) // IMAGES
}

func TestCronJobExtractor_Extract_NoJobTemplate(t *testing.T) {
	e := NewCronJobExtractor()

	obj := map[string]any{
		"metadata": map[string]any{
			"name":              "broken-cron",
			"creationTimestamp": time.Now().Format(time.RFC3339),
		},
		"spec": map[string]any{
			"schedule": "* * * * *",
			// Missing jobTemplate
		},
	}

	result := e.Extract(obj)

	assert.Equal(t, "<none>", result.Cells[7]) // CONTAINERS
	assert.Equal(t, "<none>", result.Cells[8]) // IMAGES
}
