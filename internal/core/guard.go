package core

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/forward"
	"github.com/SeptBlast/spar/internal/helm"
)

const (
	maxDetailLen = 200
	// maxDialogValue bounds one value quoted in a confirmation dialog.
	maxDialogValue = 1000

	cancelledMessage = "cancelled by user"
	// pageReloadedMessage refuses a session asked for by a reloaded page.
	pageReloadedMessage = "the page was reloaded"
)

// confirm asks the user, outside the webview, to approve an action. Without a
// dialog it denies.
func (c *Core) confirm(title, message string) error {
	if c.confirmFn == nil || !c.confirmFn(title, message) {
		return apierr.New(apierr.Forbidden, cancelledMessage)
	}
	return nil
}

// firstLine is a parser error's first line, capped, so that messages do not
// echo the parsed document.
func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return clip(s, maxDetailLen)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// ownInvalidMessages are Spar's constant invalid messages, safe to store.
var ownInvalidMessages = []string{
	"type the object name to confirm",
	"resourceVersion is required",
	"secret values are masked; reveal the secret before editing",
	invalidBase64Message,
	"too many open sessions",
	pageReloadedMessage,
	argoAutoSyncMessage,
	argoMultiSrcMessage,
	fluxSuspendedMessage,
	fluxResetMessage,
	forward.TooManyForwards,
	forward.TooManySaved,
}

// auditError is what the audit log stores for err: the code and a message
// that carries no parser or API server text.
func auditError(err error) string {
	ae := apierr.As(err)
	var msg string
	switch ae.Code {
	case apierr.Forbidden, apierr.NotFound, apierr.Conflict:
		// Anything after a colon came from a parser or the API server.
		msg, _, _ = strings.Cut(firstLine(ae.Message), ": ")
	case apierr.Invalid:
		switch {
		case slices.Contains(ownInvalidMessages, ae.Message):
			msg = ae.Message
		case strings.HasPrefix(ae.Message, bulkConfirmPrefix), strings.HasPrefix(ae.Message, drainTimeoutPrefix):
			msg = ae.Message
		case strings.HasPrefix(ae.Message, "malformed YAML"):
			msg = "malformed YAML"
		case strings.HasPrefix(ae.Message, "invalid kubeconfig"):
			msg = "invalid kubeconfig"
		default:
			msg = "invalid request"
		}
	case apierr.Unreachable:
		msg = "cluster unreachable or not connected"
		if strings.HasPrefix(ae.Message, helm.UnreachableMessage) {
			msg = "chart repository or registry unreachable"
		}
		if strings.HasPrefix(ae.Message, cloud.UnreachableMessage) {
			msg = cloud.UnreachableMessage
		}
	case apierr.Unavailable:
		msg = "a required command-line tool is not installed"
	case apierr.AuthExpired:
		msg = "credentials expired or rejected"
	default:
		msg = "internal error"
	}
	return string(ae.Code) + ": " + msg
}

// credentialPluginChanges describes every user of next whose exec or
// auth-provider stanza is new or differs from the one in prev.
func credentialPluginChanges(prev, next *clientcmdapi.Config) []string {
	var out []string
	for name, u := range next.AuthInfos {
		old := prev.AuthInfos[name]
		if old == nil {
			old = &clientcmdapi.AuthInfo{}
		}
		if u.Exec != nil && !reflect.DeepEqual(u.Exec, old.Exec) {
			line := fmt.Sprintf("user %q runs the command: %q", name, append([]string{u.Exec.Command}, u.Exec.Args...))
			for _, e := range u.Exec.Env {
				line += fmt.Sprintf(" env %q", e.Name+"="+e.Value)
			}
			out = append(out, clip(line, maxDialogValue))
		}
		if p := u.AuthProvider; p != nil && !reflect.DeepEqual(p, old.AuthProvider) {
			line := fmt.Sprintf("user %q uses the auth provider %q", name, p.Name)
			// cmd-path makes the gcp provider run a program.
			if cmd := p.Config["cmd-path"]; cmd != "" {
				line += fmt.Sprintf(" running %q", cmd+" "+p.Config["cmd-args"])
			}
			out = append(out, clip(line, maxDialogValue))
		}
	}
	slices.Sort(out)
	return out
}

// confirmCredentialPlugins requires approval when writing content to path
// would add or change a credential plugin. Content that does not parse is
// left for the write itself to refuse.
func (c *Core) confirmCredentialPlugins(path, content string) error {
	current, err := c.clusters.ReadKubeconfig(path)
	if err != nil {
		return err
	}
	next, err := clientcmd.Load([]byte(content))
	if err != nil {
		return nil //nolint:nilerr // unparseable content is refused by the write itself
	}
	prev, err := clientcmd.Load([]byte(current))
	if err != nil {
		prev = clientcmdapi.NewConfig() // unreadable today: everything is new
	}
	changes := credentialPluginChanges(prev, next)
	if len(changes) == 0 {
		return nil
	}
	return c.confirm("Allow a credential plugin?",
		fmt.Sprintf("Saving %s adds or changes a program that Spar runs when connecting:\n\n%s", path, strings.Join(changes, "\n")))
}
