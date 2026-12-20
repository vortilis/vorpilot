// cloud_names.go — the names the add-from-cloud wizard gives a cluster's
// entries: by a template the person may change, such as
// "{provider}-{project}-{region}-{name}" (the default), with text of their
// own around the parts ("work-{name}-gke").
//
// A part is the cluster's value made a slug: lower case, letters and digits,
// any other run as one "-". The text between parts may hold letters, digits,
// "-", "_" and "."; a part that comes out empty (a cluster without a region)
// leaves no doubled or dangling separator, as runs of them are folded into
// their first and the ends are trimmed. {name} is required: without it every
// cluster of a batch would get one name. Names stay within the editor's limit;
// a name taken gets -2, -3, ... at its end (uniqueCloudName).
//
// {project} is the account part of any cloud, also spelled {account},
// {profile} (AWS) and {subscription} (Azure), so one template serves all.
package backend

import (
	"fmt"
	"strings"
	"unicode"
)

// cloudDefaultTemplate is the name template when the person set none.
const cloudDefaultTemplate = "{provider}-{project}-{region}-{name}"

// cloudClassTemplate refuses a name template the wizard cannot use.
const cloudClassTemplate = "template-invalid"

// cloudTemplateFields are the parts a template may name, by their spellings.
var cloudTemplateFields = map[string]func(CloudCluster) string{
	"provider":     func(c CloudCluster) string { return c.Provider },
	"account":      func(c CloudCluster) string { return c.Account },
	"project":      func(c CloudCluster) string { return c.Account },
	"profile":      func(c CloudCluster) string { return c.Account },
	"subscription": func(c CloudCluster) string { return c.Account },
	"region":       func(c CloudCluster) string { return c.Region },
	"name":         func(c CloudCluster) string { return c.Name },
	"identity":     func(c CloudCluster) string { return c.Identity },
}

// cloudNameSeparators may stand between parts; runs of them are folded.
const cloudNameSeparators = "-_."

// cloudNameTemplate is a parsed template: text and parts in order.
type cloudNameTemplate struct {
	pieces []cloudTemplatePiece
}

// cloudTemplatePiece is text, or a part (field) when field is set.
type cloudTemplatePiece struct {
	text  string
	field func(CloudCluster) string
}

// parseCloudNameTemplate reads a template; "" is the default one.
func parseCloudNameTemplate(source string) (cloudNameTemplate, error) {
	if strings.TrimSpace(source) == "" {
		source = cloudDefaultTemplate
	}
	var t cloudNameTemplate
	hasName := false
	for rest := source; rest != ""; {
		open := strings.IndexAny(rest, "{}")
		if open < 0 {
			open = len(rest)
		}
		if err := checkTemplateText(rest[:open]); err != nil {
			return cloudNameTemplate{}, err
		}
		if open > 0 {
			t.pieces = append(t.pieces, cloudTemplatePiece{text: rest[:open]})
		}
		rest = rest[open:]
		if rest == "" {
			break
		}
		if rest[0] == '}' {
			return cloudNameTemplate{}, templateError("a } stands without its {")
		}
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			return cloudNameTemplate{}, templateError("a { is not closed")
		}
		key := rest[1:end]
		field := cloudTemplateFields[key]
		if field == nil {
			return cloudNameTemplate{}, templateError(
				"{%s} is not a part it knows: use {provider}, {project}, {region}, {name} or {identity}", key)
		}
		hasName = hasName || key == "name"
		t.pieces = append(t.pieces, cloudTemplatePiece{field: field})
		rest = rest[end+1:]
	}
	if !hasName {
		return cloudNameTemplate{}, templateError("it needs {name}, or every cluster gets the same name")
	}
	return t, nil
}

func templateError(format string, args ...any) error {
	return &cloudError{Class: cloudClassTemplate, Message: "the name template is not valid: " + fmt.Sprintf(format, args...)}
}

// checkTemplateText refuses text a name should not hold.
func checkTemplateText(text string) error {
	for _, r := range text {
		allowed := r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(cloudNameSeparators, r))
		if !allowed {
			return templateError("besides its parts it may hold letters, digits, \"-\", \"_\" and \".\", not %q", r)
		}
	}
	return nil
}

// name is c's name by the template, within the editor's limit; "cluster"
// when nothing of it is left.
func (t cloudNameTemplate) name(c CloudCluster) string {
	var b strings.Builder
	for _, piece := range t.pieces {
		if piece.field != nil {
			b.WriteString(cloudSlug(piece.field(c)))
		} else {
			b.WriteString(piece.text)
		}
	}
	name := strings.Trim(foldSeparators(b.String()), cloudNameSeparators)
	if name == "" {
		name = "cluster"
	}
	return truncateName(name, maxEntryNameLength)
}

// foldSeparators replaces each run of separators with its first.
func foldSeparators(s string) string {
	var b strings.Builder
	previous := false
	for _, r := range s {
		separator := strings.ContainsRune(cloudNameSeparators, r)
		if !separator || !previous {
			b.WriteRune(r)
		}
		previous = separator
	}
	return b.String()
}

// cloudSlug keeps letters and digits in lower case, other runs as one "-".
func cloudSlug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// truncateName cuts name to limit, leaving no separator at its end.
func truncateName(name string, limit int) string {
	if len(name) > limit {
		name = strings.TrimRight(name[:limit], cloudNameSeparators)
	}
	return name
}

// uniqueCloudName is base, or base-2, base-3, … : the first taken does not hold.
func uniqueCloudName(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for n := 2; ; n++ {
		suffix := fmt.Sprintf("-%d", n)
		candidate := truncateName(base, maxEntryNameLength-len(suffix)) + suffix
		if !taken(candidate) {
			return candidate
		}
	}
}
