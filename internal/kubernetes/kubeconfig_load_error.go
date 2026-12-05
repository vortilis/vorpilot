// kubeconfig_load_error.go — what is wrong with a kubeconfig that does not
// load, told without the text of the error.
//
// client-go's errors may carry the file's content: a name listed twice in
// clusters, users or contexts fails the conversion with the whole list printed
// (%v of []NamedAuthInfo — tokens, passwords and client-key-data of every user
// in the file). So nothing shown or logged may quote such an error. This file
// reduces it to a class (file not found, permission denied, refused by the
// system, another read failure with the system's words, a name defined twice,
// invalid YAML at a line, not a valid kubeconfig) taken from the error's type
// or from fixed parts of its text; the only text copied out is a file path, a
// line number, a duplicated name and a system error message, none of them a
// credential.
//
// Scout loads the kubeconfig through newKubeconfigClientConfig, whose loader
// turns client-go's load error into a KubeconfigLoadError at the source: the
// manager's start, the file watcher's reload and every client built for a
// context — whose error becomes the cluster's message in the UI — carry the
// description only. A client config refused by client-go's validation, which
// may quote a proxy-url, has its credentials hidden (redactCredentials).
package kubernetes

import (
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// KubeconfigLoadError is a kubeconfig that does not load, told in
// DescribeKubeconfigLoadError's words: safe to log and to show. client-go's
// error is not kept, so nothing can print it by unwrapping.
type KubeconfigLoadError struct {
	// Problem is the description, e.g. `/home/u/.kube/a.yaml: user "admin" is
	// defined more than once in this file`.
	Problem string
}

func (e *KubeconfigLoadError) Error() string { return e.Problem }

// describingLoader is client-go's loading rules with the load errors replaced
// by KubeconfigLoadError. Everything else — the merge of the files, a deferred
// client config's in-cluster fallback — is client-go's own.
type describingLoader struct {
	*clientcmd.ClientConfigLoadingRules
}

// Load merges the files as client-go does; its error is described.
func (l describingLoader) Load() (*clientcmdapi.Config, error) {
	config, err := l.ClientConfigLoadingRules.Load()
	if err != nil {
		return config, &KubeconfigLoadError{Problem: DescribeKubeconfigLoadError(err)}
	}
	return config, nil
}

// GetStartingConfig is client-go's, which loads through the rules themselves;
// its error is described too.
func (l describingLoader) GetStartingConfig() (*clientcmdapi.Config, error) {
	config, err := l.ClientConfigLoadingRules.GetStartingConfig()
	if err != nil {
		return nil, &KubeconfigLoadError{Problem: DescribeKubeconfigLoadError(err)}
	}
	return config, nil
}

// urlUserinfoRe matches the "user:password@" part of a well-formed URL in a text.
var urlUserinfoRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s"]*@`)

// redactCredentials hides, in err's text, the user and password of the
// proxy-urls of config's clusters, then of any other URL. A kubeconfig that
// loads can still be refused by client-go's validation with the proxy-url
// quoted — `invalid 'proxy-url' "<url>" for cluster ...`, plus url.Parse's
// own %q of it — and that refusal becomes the cluster's message in the UI.
// The refused value is malformed by definition (no scheme, a "/" or a space
// in the password), so it is found by its value, as written and as %q
// writes it, not by a URL pattern. err is returned as is when nothing is hidden.
func redactCredentials(err error, config *clientcmdapi.Config) error {
	text := err.Error()
	redacted := text
	if config != nil {
		for _, cluster := range config.Clusters {
			if cluster == nil {
				continue
			}
			proxy := cluster.ProxyURL
			masked, user, hasUserinfo := maskUserinfo(proxy)
			if !hasUserinfo {
				continue
			}
			redacted = strings.ReplaceAll(redacted, quotedInner(proxy), quotedInner(masked))
			redacted = strings.ReplaceAll(redacted, proxy, masked)
			if user != "" {
				// With no scheme url.Parse takes the user for one, and client-go
				// quotes it: `unsupported scheme "<user>"`. Only quoted, so no
				// other word of the text is touched.
				redacted = strings.ReplaceAll(redacted, `"`+quotedInner(user)+`"`, `"…"`)
			}
		}
	}
	redacted = urlUserinfoRe.ReplaceAllString(redacted, "${1}…@")
	if redacted == text {
		return err
	}
	return errors.New(redacted)
}

// maskUserinfo replaces what comes before the last "@" of a proxy-url — its
// user and password, after the scheme if there is one — with "…", and
// returns the user too.
func maskUserinfo(proxy string) (masked, user string, ok bool) {
	at := strings.LastIndex(proxy, "@")
	if at < 0 {
		return proxy, "", false
	}
	start := 0
	if scheme := strings.Index(proxy, "://"); scheme >= 0 && scheme < at {
		start = scheme + len("://")
	}
	user, _, _ = strings.Cut(proxy[start:at], ":")
	return proxy[:start] + "…" + proxy[at:], user, true
}

// quotedInner is s as %q writes it, without the quotes.
func quotedInner(s string) string {
	quoted := strconv.Quote(s)
	return quoted[1 : len(quoted)-1]
}

// LoadKubeconfig merges the kubeconfig files in use (KUBECONFIG, or
// ~/.kube/config) as client-go does; its error is a KubeconfigLoadError, safe
// to show and to log.
func LoadKubeconfig() (*clientcmdapi.Config, error) {
	return describingLoader{clientcmd.NewDefaultClientConfigLoadingRules()}.Load()
}

// newKubeconfigClientConfig is client-go's non-interactive client config over
// the default loading rules (KUBECONFIG, or ~/.kube/config), whose load errors
// quote nothing of the files.
func newKubeconfigClientConfig(overrides *clientcmd.ConfigOverrides) clientcmd.ClientConfig {
	loader := describingLoader{clientcmd.NewDefaultClientConfigLoadingRules()}
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loader, overrides)
}

// maxDuplicateNameLength caps the name quoted from a duplicate-name error: a
// Kubernetes name is at most 253 characters, anything longer is not a name.
const maxDuplicateNameLength = 253

var (
	// loadingFileRe matches client-go's wrapping of one file's failure in a
	// multi-file load: `error loading config file "<path>": <error>`.
	loadingFileRe = regexp.MustCompile(`^error loading config file "([^"]*)": `)
	// duplicateNameRe matches client-go's conversion error for a name listed
	// twice. Only the list's kind and the name are taken, never the list.
	duplicateNameRe = regexp.MustCompile(`\*\[\]Named(Cluster|AuthInfo|Context|Extension) into .*?: duplicate name "(.*?)" in list`)
	// yamlLineRe matches the line number of a YAML syntax error.
	yamlLineRe = regexp.MustCompile(`yaml: line (\d+):`)
)

// duplicateKinds maps client-go's list type to the word the user knows.
var duplicateKinds = map[string]string{
	"Cluster":   "cluster",
	"AuthInfo":  "user",
	"Context":   "context",
	"Extension": "extension",
}

// DescribeKubeconfigLoadError returns what is wrong with err, an error of
// loading kubeconfig (clientcmd.LoadFromFile, clientcmd.Load or a loading
// rules' Load), in words that never quote the error's text: safe to show and
// to log. An aggregate of several files' failures is described file by file.
// Returns "" for nil.
func DescribeKubeconfigLoadError(err error) string {
	if err == nil {
		return ""
	}
	var aggregate utilerrors.Aggregate
	if errors.As(err, &aggregate) {
		parts := make([]string, 0, len(aggregate.Errors()))
		for _, one := range aggregate.Errors() {
			parts = append(parts, DescribeKubeconfigLoadError(one))
		}
		return strings.Join(parts, "; ")
	}
	text := err.Error()
	if match := loadingFileRe.FindStringSubmatch(text); match != nil {
		// The file's own error is printed with %v after the path: its type is
		// lost, only its text is left to classify.
		return match[1] + ": " + describeFileError(nil, match[1], text[len(match[0]):])
	}
	return describeFileError(err, "", text)
}

// describeFileError classifies one file's failure: a read of the file that
// failed (a *fs.PathError, or its text "open <path>: …" / "read <path>: …"
// once an aggregate lost the type) by the system's error alone, never by the
// rest of the text, which may hold the file's content; else a parse of it.
func describeFileError(err error, path, text string) string {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return describeReadError(pathErr.Err)
	}
	if path != "" {
		for _, op := range []string{"open ", "read "} {
			if prefix := op + path + ": "; strings.HasPrefix(text, prefix) {
				return describeReadErrorText(text[len(prefix):])
			}
		}
	}
	if match := duplicateNameRe.FindStringSubmatch(text); match != nil && len(match[2]) <= maxDuplicateNameLength {
		return duplicateKinds[match[1]] + ` "` + match[2] + `" is defined more than once in this file`
	}
	if match := yamlLineRe.FindStringSubmatch(text); match != nil {
		return "not valid YAML at line " + match[1]
	}
	return "not a valid kubeconfig"
}

// describeReadError tells why the system did not let the file be read.
func describeReadError(errno error) string {
	switch {
	case errors.Is(errno, fs.ErrNotExist):
		return "file not found"
	case errors.Is(errno, syscall.EPERM): // before ErrPermission, which EPERM also is
		return readRefusedBySystem
	case errors.Is(errno, fs.ErrPermission):
		return "permission denied"
	case errors.Is(errno, syscall.EISDIR):
		return "is a directory, not a file"
	case errors.Is(errno, syscall.ENOTDIR):
		return "a part of its path is a file, not a directory"
	}
	return describeReadErrorText(errno.Error())
}

// readRefusedBySystem: EPERM, not EACCES — the file's mode allows reading,
// the system does not: on macOS, a folder such as Downloads the app was not
// given (TCC).
const readRefusedBySystem = "the system does not let the app read it (on macOS, see Privacy & Security)"

// describeReadErrorText tells a read failure by the system's text of it — an
// OS message, never the file's content. One the classes do not know is
// quoted, so too many open files or an I/O error is not taken for a broken
// file (nor a Windows message in another language).
func describeReadErrorText(text string) string {
	switch {
	case strings.Contains(text, "no such file or directory"):
		return "file not found"
	case strings.Contains(text, "operation not permitted"):
		return readRefusedBySystem
	case strings.Contains(text, "permission denied") || strings.Contains(text, "Access is denied"):
		return "permission denied"
	case strings.Contains(text, "is a directory"):
		return "is a directory, not a file"
	case strings.Contains(text, "not a directory"):
		return "a part of its path is a file, not a directory"
	}
	return "cannot be read (" + text + ")"
}
