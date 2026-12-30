// Package cloud discovers EKS, GKE and AKS clusters with the user's own aws,
// gcloud and az command-line tools and writes them to Spar-managed
// kubeconfig files (spec §6.3, "Cloud accounts").
//
// The tools are run directly with separate arguments, never through a shell,
// and only when a caller asks: nothing here starts on its own. Standard
// output is parsed and never shown or logged, identifiers are validated
// before they are used, and no token, key or certificate credential is stored.
package cloud

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/SeptBlast/spar/internal/apierr"
)

// UnreachableMessage starts the message of an unreachable error from here.
const UnreachableMessage = "cloud service unreachable"

const (
	defaultTimeout   = 90 * time.Second
	defaultMaxOutput = 16 << 20
	maxStderr        = 64 << 10
	maxErrorText     = 600
	maxErrorLines    = 5
)

// Client runs the cloud command-line tools. The zero value is ready to use.
type Client struct {
	// Timeout bounds one command; zero means the default.
	Timeout time.Duration
	// MaxOutput bounds a command's standard output in bytes.
	MaxOutput int
}

type tool struct{ name, hint string }

var (
	awsCLI    = tool{"aws", "Install the AWS CLI (brew install awscli) and sign in with 'aws configure' or 'aws sso login'."}
	gcloudCLI = tool{"gcloud", "Install the Google Cloud CLI (brew install --cask google-cloud-sdk) and run 'gcloud auth login'."}
	azCLI     = tool{"az", "Install the Azure CLI (brew install azure-cli) and run 'az login'."}
)

// nonInteractive stops the tools from paging, prompting or colouring.
var nonInteractive = []string{
	"AWS_PAGER=",
	"AWS_CLI_AUTO_PROMPT=off",
	"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
	"AZURE_CORE_NO_COLOR=true",
}

// limited keeps at most limit bytes and reports overflow through exceeded.
type limited struct {
	buf      bytes.Buffer
	limit    int
	exceeded func()
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.limit - l.buf.Len(); len(p) > room {
		l.buf.Write(p[:max(room, 0)])
		if l.exceeded != nil {
			l.exceeded()
		}
		return len(p), nil // keep draining until the process is killed
	}
	return l.buf.Write(p)
}

// run executes t with args and returns its standard output. what names the
// command in errors and must not contain user data.
func (c *Client) run(ctx context.Context, t tool, what string, args ...string) ([]byte, error) {
	out, _, err := c.exec(ctx, t, what, args...)
	return out, err
}

// incomplete are how a tool that exits 0 says its listing has holes, such as
// gcloud when a zone does not answer.
var incomplete = []string{"may be incomplete", "did not respond", "results are incomplete", "partial results"}

// list is run for a command that lists clusters: a warning that the listing
// is partial marks r incomplete, so nothing is reported as gone.
func (c *Client) list(ctx context.Context, r *Result, t tool, what string, args ...string) ([]byte, error) {
	out, stderr, err := c.exec(ctx, t, what, args...)
	if err == nil {
		low := strings.ToLower(stderr)
		if slices.ContainsFunc(incomplete, func(n string) bool { return strings.Contains(low, n) }) {
			r.complete = false
			r.warn("%s returned a partial list: %s", what, readable(stderr))
		}
	}
	return out, err
}

func (c *Client) exec(ctx context.Context, t tool, what string, args ...string) ([]byte, string, error) {
	path, err := exec.LookPath(t.name)
	if err != nil {
		return nil, "", apierr.New(apierr.Unavailable, "the %s command was not found on PATH: %s", t.name, t.hint)
	}
	if ctx.Err() != nil {
		return nil, "", cancelled(what)
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	limit := c.MaxOutput
	if limit <= 0 {
		limit = defaultMaxOutput
	}
	runCtx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	killCtx, kill := context.WithCancel(runCtx)
	defer kill()

	tooBig := false
	stdout := &limited{limit: limit, exceeded: func() { tooBig = true; kill() }}
	stderr := &limited{limit: maxStderr}
	cmd := exec.CommandContext(killCtx, path, args...) //nolint:gosec // fixed tool names; validated, separate arguments; no shell
	cmd.Env = append(os.Environ(), nonInteractive...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// gcloud and az are wrapper scripts: end their children too, and do not
	// wait for one that keeps a pipe open.
	ownProcessGroup(cmd)
	cmd.WaitDelay = time.Second
	err = cmd.Run()
	switch {
	case ctx.Err() != nil:
		return nil, "", cancelled(what)
	case tooBig:
		return nil, "", apierr.New(apierr.Internal, "%s printed more than %d bytes", what, limit)
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, "", apierr.New(apierr.Unreachable, "%s: %s did not answer within %s", UnreachableMessage, what, timeout)
	case err != nil && !errors.Is(err, exec.ErrWaitDelay):
		return nil, "", failure(what, stderr.buf.String())
	}
	return stdout.buf.Bytes(), stderr.buf.String(), nil
}

func cancelled(what string) error {
	return apierr.New(apierr.Conflict, "cancelled: %s", what)
}

var failureClasses = []struct {
	code    apierr.Code
	needles []string
}{
	{apierr.AuthExpired, []string{
		"expiredtoken", "token has expired", "expired token", "sso session", "aws sso login", "az login",
		"gcloud auth login", "unable to locate credentials", "reauthentication", "invalidclienttokenid",
		"unrecognizedclientexception", "aadsts", "refresh token",
	}},
	{apierr.Forbidden, []string{
		"accessdenied", "access denied", "not authorized", "authorizationfailed", "permission_denied",
		"does not have permission", "unauthorizedoperation", "forbidden",
	}},
	{apierr.Unreachable, []string{
		"could not connect to the endpoint", "max retries exceeded", "failed to establish a new connection",
		"network is unreachable", "no such host", "name or service not known", "nodename nor servname",
		"connection timed out", "connection refused",
	}},
	{apierr.NotFound, []string{"resourcenotfound", "not_found", "could not be found"}},
}

// failure turns a non-zero exit into an error carrying the tool's own words,
// with anything that looks like a credential removed.
func failure(what, stderr string) error {
	low := strings.ToLower(stderr)
	code := apierr.Internal
	for _, class := range failureClasses {
		for _, n := range class.needles {
			if strings.Contains(low, n) {
				code = class.code
				break
			}
		}
		if code != apierr.Internal {
			break
		}
	}
	text := readable(stderr)
	if text == "" {
		text = "the command failed without a message"
	}
	if code == apierr.Unreachable {
		return apierr.New(code, "%s: %s: %s", UnreachableMessage, what, text)
	}
	return apierr.New(code, "%s failed: %s", what, text)
}

var secretPatterns = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?is)-----BEGIN [^-]*-----.*?(-----END [^-]*-----|$)`), "[redacted]"},
	// An Authorization header, whatever its scheme, to the end of the line.
	{regexp.MustCompile(`(?im)(authorization(?:\\*["'])?\s*[:=]\s*).+$`), "${1}[redacted]"},
	// user:password@ in a URL, such as a proxy's.
	{regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s"']+@`), "${1}[redacted]@"},
	// The signature of an Azure shared access signature.
	{regexp.MustCompile(`(?i)(\bsig=)[^&\s"']+`), "${1}[redacted]"},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]*)?`), "[redacted]"},
	{regexp.MustCompile(`\bya29\.[A-Za-z0-9_.-]+`), "[redacted]"},
	{regexp.MustCompile(`\bk8s-aws-v1\.[A-Za-z0-9_-]+`), "[redacted]"},
	{regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{12,}\b`), "[redacted]"},
	{regexp.MustCompile(`(?i)\bbearer\s+\S+`), "Bearer [redacted]"},
	// name=value and "name": "value", also with JSON quotes escaped.
	{regexp.MustCompile(`(?i)([A-Za-z_-]*(?:token|secret|password|signature|access[_-]?key)[A-Za-z_-]*(?:\\*["'])?\s*[:=]\s*(?:\\*["'])?)[^\s"'&,}\\]+`), "${1}[redacted]"},
}

var longRun = regexp.MustCompile(`[A-Za-z0-9+/=_%~-]{40,}`)

// pathWords are segments that mark a run with slashes as a path or a resource
// name rather than a base64 secret.
var pathWords = []string{
	"Users", "home", "usr", "opt", "var", "lib", "bin", "Library",
	"subscriptions", "resourceGroups", "resourcegroups", "providers", "managedClusters",
	"projects", "locations", "zones", "clusters", "cluster",
	"assumed-role", "role", "user",
}

func pathLike(s string) bool {
	if !strings.Contains(s, "/") || strings.ContainsAny(s, "+=%") {
		return false
	}
	if (s[0] == '/' || s[0] == '~') && strings.Count(s, "/") > 1 {
		return true
	}
	return slices.ContainsFunc(strings.Split(s, "/"), func(seg string) bool { return slices.Contains(pathWords, seg) })
}

func redact(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	// Anything else long and mixed is taken for a key or token.
	return longRun.ReplaceAllStringFunc(s, func(m string) string {
		if !pathLike(m) && strings.ContainsFunc(m, unicode.IsUpper) && strings.ContainsFunc(m, unicode.IsLower) && strings.ContainsFunc(m, unicode.IsDigit) {
			return "[redacted]"
		}
		return m
	})
}

// readable is the first lines of stderr, redacted and without control
// characters.
func readable(stderr string) string {
	var lines []string
	for line := range strings.SplitSeq(redact(stderr), "\n") {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return -1
		}, line))
		if line != "" {
			lines = append(lines, line)
		}
		if len(lines) == maxErrorLines {
			break
		}
	}
	text := strings.Join(lines, " / ")
	if len(text) > maxErrorText {
		text = strings.ToValidUTF8(text[:maxErrorText], "") + "..."
	}
	return text
}
