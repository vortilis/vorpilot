// annotations.go defines K8s annotation/label keys and values that Scout stamps
// on resources created via the operations package (CronJob manual trigger, Job
// retrigger). Centralizing them here enforces consistency and makes future brand
// renames a single-file change.
//
// Breaking change (2026-04): previous prefix "scout.io/" and value
// "scout" are replaced by "vortilis.com/" and "vorpilot". Existing in-cluster
// resources stamped with the old keys are NOT migrated — Scout will not recognize
// them after upgrade.
package operations

const (
	// annDomain is the single source of truth for operations-owned K8s metadata domain.
	annDomain = "vortilis.com"

	// --- CronJob trigger (see cronjob.go createJobFromCronJob) ---

	// AnnSourceCronjob identifies the CronJob that a manually-triggered Job originated from.
	// Used as both label (for selector matching) and annotation (for human-readable trace).
	AnnSourceCronjob = annDomain + "/source-cronjob"

	// AnnTriggeredBy identifies the system that created the Job (value: TriggeredByValue).
	// Shared between CronJob trigger and Job retrigger.
	AnnTriggeredBy = annDomain + "/triggered-by"

	// AnnTriggerTimestamp records unix-epoch creation time (label, for numeric sorting).
	// Shared between CronJob trigger and Job retrigger.
	AnnTriggerTimestamp = annDomain + "/trigger-timestamp"

	// AnnTriggeredManually marks a Job as manually triggered (annotation, value: "true").
	AnnTriggeredManually = annDomain + "/triggered-manually"

	// AnnTriggerTime records RFC3339 UTC creation time (annotation, for humans).
	AnnTriggerTime = annDomain + "/trigger-time"

	// --- Job retrigger (see job_retrigger.go createJobFromExistingJob) ---

	// AnnSourceJob identifies the Job that a retriggered Job was cloned from.
	// Used as both label and annotation.
	AnnSourceJob = annDomain + "/source-job"

	// AnnRetriggered marks a Job as a retrigger of an existing Job (annotation, value: "true").
	AnnRetriggered = annDomain + "/retriggered"

	// AnnRetriggerTime records RFC3339 UTC retrigger time (annotation).
	AnnRetriggerTime = annDomain + "/retrigger-time"

	// AnnSourceJobUID records the UID of the source Job (annotation, for strong identity).
	AnnSourceJobUID = annDomain + "/source-job-uid"

	// --- Values ---

	// TriggeredByValue is the canonical product identifier stamped into AnnTriggeredBy.
	// Replaces legacy value "scout" (breaking change).
	TriggeredByValue = "vorpilot"
)
