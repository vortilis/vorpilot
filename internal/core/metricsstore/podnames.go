// podnames.go — the names of an object's pods, as a PromQL regex.
//
// The usage history reads a workload's pods from the store by name, including
// pods long gone, so the pattern must repeat exactly how Kubernetes names
// them; nothing else in a store says which workload a container belonged to
// without kube-state-metrics.
//
//   - ReplicaSet, DaemonSet, Job pods: the controller's generateName is
//     "<name>-" (getPodsPrefix in k8s.io/kubernetes pkg/controller), which the
//     API server cuts to 58 characters and follows with 5 random characters
//     of bcdfghjklmnpqrstvwxz2456789 (k8s.io/apiserver
//     pkg/storage/names/generate.go: maxGeneratedNameLength, alphanums). So a
//     long name loses its dash, then its own tail.
//   - Indexed Job pods: generateName "<job>-<index>-"; when that is longer
//     than 58 the job name is cut to make room and the index kept
//     (podGenerateNameWithIndex in pkg/controller/job), so the cut depends on
//     the number of digits of the index — one alternative per digit count.
//   - CronJob: its Jobs are "<cronjob>-<scheduled time in minutes since the
//     epoch>" (getJobName in pkg/controller/cronjob; 8 digits until the 22nd
//     century), never cut (a CronJob name has at most 52 characters), and
//     their pods follow the Job rules above. Past runs may have used another
//     completion mode, so both forms are matched.
//   - StatefulSet pods: "<name>-<ordinal>".
//   - Deployment: the pods of each of its ReplicaSets, each cut on its own.
//
// Names are DNS subdomains; regexp.QuoteMeta escapes the dots. Prometheus
// anchors =~ at both ends.
package metricsstore

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	// maxGeneratedNameLength is the API server's cut of a generateName.
	maxGeneratedNameLength = 58
	// generatedSuffix is the API server's random suffix of a generated name.
	generatedSuffix = `[bcdfghjklmnpqrstvwxz2456789]{5}`
	// cronJobMinuteDigits is the length of a CronJob's scheduled minute in its
	// Jobs' names (minutes since the epoch: 8 digits from 1989 to 2160).
	cronJobMinuteDigits = 8
	// maxIndexDigits bounds the index alternatives of an indexed Job.
	maxIndexDigits = 6
)

// nameSegment is a literal or a run of digits of a name template.
type nameSegment struct {
	literal string
	digits  int
}

// nameTemplate is a name some of whose characters are digits not known in
// advance (a CronJob's minute, a Job's index); its length is exact.
type nameTemplate []nameSegment

func literal(s string) nameTemplate { return nameTemplate{{literal: s}} }

func (t nameTemplate) then(more ...nameSegment) nameTemplate {
	out := make(nameTemplate, 0, len(t)+len(more))
	return append(append(out, t...), more...)
}

func (t nameTemplate) length() int {
	n := 0
	for _, segment := range t {
		n += len(segment.literal) + segment.digits
	}
	return n
}

// truncate keeps the first max characters.
func (t nameTemplate) truncate(max int) nameTemplate {
	out := make(nameTemplate, 0, len(t))
	for _, segment := range t {
		if max <= 0 {
			break
		}
		switch {
		case segment.digits > 0:
			n := min(segment.digits, max)
			out = append(out, nameSegment{digits: n})
			max -= n
		default:
			n := min(len(segment.literal), max)
			out = append(out, nameSegment{literal: segment.literal[:n]})
			max -= n
		}
	}
	return out
}

func (t nameTemplate) regex() string {
	var b strings.Builder
	for _, segment := range t {
		if segment.digits > 0 {
			fmt.Fprintf(&b, "[0-9]{%d}", segment.digits)
		} else {
			b.WriteString(regexp.QuoteMeta(segment.literal))
		}
	}
	return b.String()
}

// generatedAmong matches the names the API server generates from any of
// prefixes. The suffix is written once: it follows the cut prefix whatever its
// length, and an object with many prefixes (a Deployment's ReplicaSets) would
// otherwise repeat it in every alternative.
func generatedAmong(prefixes []nameTemplate) string {
	parts := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		parts[i] = prefix.truncate(maxGeneratedNameLength).regex()
	}
	if len(parts) == 1 {
		return parts[0] + generatedSuffix
	}
	return "(?:" + strings.Join(parts, "|") + ")" + generatedSuffix
}

// controllerPrefix is the generateName of the pods of a ReplicaSet, a
// DaemonSet or a non-indexed Job named name.
func controllerPrefix(name string) nameTemplate {
	return literal(name + "-")
}

// controllerPods matches the pods of a ReplicaSet, a DaemonSet or a
// non-indexed Job named name.
func controllerPods(name string) string {
	return generatedAmong([]nameTemplate{controllerPrefix(name)})
}

// statefulSetPods matches the pods of a StatefulSet.
func statefulSetPods(name string) string {
	return regexp.QuoteMeta(name) + "-[0-9]+"
}

// exactPod matches one pod.
func exactPod(name string) string {
	return regexp.QuoteMeta(name)
}

// jobPrefixes are the generateNames of the pods of a Job whose name is job:
// the non-indexed one, and with indexed the indexed ones for indexes of up to
// indexDigits digits. An indexed Job keeps the non-indexed form too: before
// Kubernetes 1.28 its pods carried no index in their names,
// and a CronJob's past runs may have used either mode. The forms never
// overlap: an indexed name has digits and a dash where the other has the
// random suffix.
func jobPrefixes(job nameTemplate, indexed bool, indexDigits int) []nameTemplate {
	prefixes := []nameTemplate{job.then(nameSegment{literal: "-"})}
	if !indexed {
		return prefixes
	}
	for digits := 1; digits <= indexDigits; digits++ {
		appendIndex := nameTemplate{{literal: "-"}, {digits: digits}, {literal: "-"}}
		prefix := job.then(appendIndex...)
		if prefix.length() > maxGeneratedNameLength {
			prefix = job.truncate(maxGeneratedNameLength - appendIndex.length()).then(appendIndex...)
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

// jobPods matches the pods of a Job whose name is job (see jobPrefixes).
func jobPods(job nameTemplate, indexed bool, indexDigits int) string {
	return generatedAmong(jobPrefixes(job, indexed, indexDigits))
}

// cronJobPods matches the pods of every run of a CronJob, in both completion
// modes; indexDigits bounds the index of an indexed run.
func cronJobPods(cronJob string, indexDigits int) string {
	return jobPods(literal(cronJob+"-").then(nameSegment{digits: cronJobMinuteDigits}), true, indexDigits)
}

// indexDigitsFor is the number of digits of the largest index of an indexed
// Job with completions completions (at least one, at most maxIndexDigits).
func indexDigitsFor(completions int32) int {
	if completions <= 1 {
		return 1
	}
	return min(len(strconv.Itoa(int(completions-1))), maxIndexDigits)
}
