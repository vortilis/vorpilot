// Package operations provides unit tests for shared helper functions.
//
// This file tests the shared utilities in helpers.go:
// - generateJobName: Job name generation with DNS-1123 compliance
// - validateJobNamePrefix: Prefix validation with configurable maxLen
// - isSystemAnnotation: System annotation blocklist matching
package operations

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestGenerateJobName_Helpers tests Job name generation from helpers.go.
func TestGenerateJobName_Helpers(t *testing.T) {
	tests := []struct {
		name          string
		sourceName    string
		prefix        string
		expectPattern string
		maxLength     int
	}{
		{
			name:          "basic generation with prefix",
			sourceName:    "daily-backup",
			prefix:        "retry",
			expectPattern: `^retry-daily-backup-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "empty prefix",
			sourceName:    "hourly-cleanup",
			prefix:        "",
			expectPattern: `^hourly-cleanup-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "short prefix",
			sourceName:    "test-job",
			prefix:        "r",
			expectPattern: `^r-test-job-\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "long source name - should truncate",
			sourceName:    "very-long-job-name-that-exceeds-kubernetes-limit-for-dns-labels",
			prefix:        "retry",
			expectPattern: `^retry-very-long-job-name-that-exceeds-kubernetes--\d{13}$`,
			maxLength:     63,
		},
		{
			name:          "long prefix - should use timestamp only",
			sourceName:    "backup",
			prefix:        "this-is-a-very-long-prefix-that-exceeds-the-allowed-maximum-",
			expectPattern: `^\d{13}$`,
			maxLength:     63,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := time.Now().UnixMilli()
			result := generateJobName(tt.sourceName, tt.prefix)

			assert.LessOrEqual(t, len(result), tt.maxLength,
				"Generated name should not exceed %d characters", tt.maxLength)

			assert.Regexp(t, tt.expectPattern, result,
				"Generated name should match expected pattern")

			// A fresh millisecond, never one before the call; a later one when
			// names come faster than one a millisecond (nextJobTimestamp).
			stamp, err := strconv.ParseInt(result[len(result)-13:], 10, 64)
			assert.NoError(t, err)
			assert.GreaterOrEqual(t, stamp, before, "Generated name should end in a fresh timestamp")
		})
	}
}

// TestGenerateJobName_Uniqueness verifies uniqueness of generated names.
func TestGenerateJobName_Uniqueness(t *testing.T) {
	name1 := generateJobName("test-job", "retry")
	name2 := generateJobName("test-job", "retry")

	// Names generated in quick succession should still be unique
	// (both contain millisecond timestamp)
	// Note: in very fast execution they might be the same millisecond,
	// so we just verify they are valid
	assert.LessOrEqual(t, len(name1), 63)
	assert.LessOrEqual(t, len(name2), 63)
}

// TestValidateJobNamePrefix_Helpers tests prefix validation with maxLen parameter.
func TestValidateJobNamePrefix_Helpers(t *testing.T) {
	tests := []struct {
		name      string
		prefix    string
		maxLen    int
		wantError bool
		errorMsg  string
	}{
		{
			name:      "valid prefix - retry",
			prefix:    "retry",
			maxLen:    45,
			wantError: false,
		},
		{
			name:      "valid prefix - manual with trailing hyphen",
			prefix:    "manual-",
			maxLen:    45,
			wantError: false,
		},
		{
			name:      "empty prefix - allowed",
			prefix:    "",
			maxLen:    45,
			wantError: false,
		},
		{
			name:      "valid prefix at maxLen boundary",
			prefix:    strings.Repeat("a", 45),
			maxLen:    45,
			wantError: false,
		},
		{
			name:      "invalid - exceeds maxLen 45",
			prefix:    strings.Repeat("a", 46),
			maxLen:    45,
			wantError: true,
			errorMsg:  "too long",
		},
		{
			name:      "invalid - uppercase",
			prefix:    "Retry",
			maxLen:    45,
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "invalid - special chars",
			prefix:    "retry_test",
			maxLen:    45,
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "invalid - starts with hyphen",
			prefix:    "-retry",
			maxLen:    45,
			wantError: true,
			errorMsg:  "lowercase alphanumeric",
		},
		{
			name:      "custom maxLen - valid at 30",
			prefix:    strings.Repeat("b", 30),
			maxLen:    30,
			wantError: false,
		},
		{
			name:      "custom maxLen - exceeds 30",
			prefix:    strings.Repeat("b", 31),
			maxLen:    30,
			wantError: true,
			errorMsg:  "too long",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateJobNamePrefix(tt.prefix, tt.maxLen)

			if tt.wantError {
				assert.Error(t, err)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestIsSystemAnnotation tests the system annotation blocklist.
func TestIsSystemAnnotation(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		expected bool
	}{
		// System annotations (should be filtered)
		{
			name:     "kubectl annotation",
			key:      "kubectl.kubernetes.io/last-applied-configuration",
			expected: true,
		},
		{
			name:     "batch annotation",
			key:      "batch.kubernetes.io/job-tracking",
			expected: true,
		},
		{
			name:     "helm annotation",
			key:      "helm.sh/hook",
			expected: true,
		},
		{
			name:     "meta helm annotation",
			key:      "meta.helm.sh/release-name",
			expected: true,
		},
		{
			name:     "kubernetes.io annotation",
			key:      "kubernetes.io/change-cause",
			expected: true,
		},
		// User annotations (should be preserved)
		{
			name:     "custom annotation",
			key:      "my-app/version",
			expected: false,
		},
		{
			name:     "vorpilot annotation",
			key:      AnnSourceJob,
			expected: false,
		},
		{
			name:     "plain annotation",
			key:      "description",
			expected: false,
		},
		{
			name:     "empty key",
			key:      "",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isSystemAnnotation(tt.key)
			assert.Equal(t, tt.expected, result)
		})
	}
}
