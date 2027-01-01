package core

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
)

// A kubeconfig edit can take a guard away without touching the tags: they are
// bound to a file and context name, so a renamed context, or a second context
// for a guarded server, starts untagged.

// confirmGuardLoss compares the contexts of path with those of content. When
// a guarded context disappears, or a new route to a guarded server appears,
// it needs the user's confirmation and returns the guards to copy, keyed by
// context name: to the one new context with a removed context's cluster and
// user, and to every new route to a guarded server. Content that the write
// will refuse is left to the write.
func (c *Core) confirmGuardLoss(path, content string) (map[string]config.ClusterTags, error) {
	next, err := clientcmd.Load([]byte(content))
	if err != nil || len(next.Contexts) == 0 {
		return map[string]config.ClusterTags{}, nil //nolint:nilerr // refused by the write itself
	}
	current, err := c.clusters.ReadKubeconfig(path)
	if err != nil {
		return nil, err
	}
	prev, err := clientcmd.Load([]byte(current))
	broken := err != nil
	if broken {
		prev = clientcmdapi.NewConfig() // go by the loaded clusters
	}

	here := map[string]cluster.Info{} // loaded contexts of path, by name
	guardedServers := map[string]config.ClusterTags{}
	for _, info := range c.clusters.List() {
		if sameFile(info.File, path) {
			here[info.Name] = info
		}
		if s := normalizeServer(info.Server); s != "" && guarded(info.Tags) {
			guardedServers[s] = addGuards(guardedServers[s], info.Tags)
		}
	}
	existed := func(name string) bool {
		_, loaded := here[name]
		return loaded || prev.Contexts[name] != nil
	}

	carry := map[string]config.ClusterTags{}
	var lost []string
	for _, name := range slices.Sorted(maps.Keys(here)) {
		tags := here[name].Tags
		old := prev.Contexts[name]
		// A context already gone from the file is not this write's loss.
		if !guarded(tags) || next.Contexts[name] != nil || (old == nil && !broken) {
			continue
		}
		lost = append(lost, fmt.Sprintf("context %q (%s)", name, guardNames(tags)))
		if old == nil {
			continue
		}
		var renamed []string
		for n, ctx := range next.Contexts {
			if !existed(n) && ctx.Cluster == old.Cluster && ctx.AuthInfo == old.AuthInfo {
				renamed = append(renamed, n)
			}
		}
		if len(renamed) == 1 {
			carry[renamed[0]] = addGuards(carry[renamed[0]], tags)
		}
	}
	for name := range next.Contexts {
		server := normalizeServer(serverOf(next, name))
		tags, ok := guardedServers[server]
		if !ok {
			continue
		}
		was := serverOf(prev, name)
		if was == "" {
			was = here[name].Server
		}
		if existed(name) && normalizeServer(was) == server {
			continue // not a new route
		}
		carry[name] = addGuards(carry[name], tags)
	}
	maps.DeleteFunc(carry, func(name string, add config.ClusterTags) bool {
		have := here[name].Tags
		return addGuards(have, add).Equal(have)
	})
	if len(lost) == 0 && len(carry) == 0 {
		return carry, nil
	}

	msg := fmt.Sprintf("Saving %s changes which contexts are protected.", path)
	if len(lost) > 0 {
		msg += "\n\nRemoved or renamed; their guard will not apply to these names any more:\n" + clip(strings.Join(lost, "\n"), maxDialogValue)
	}
	if len(carry) > 0 {
		var lines []string
		for _, name := range slices.Sorted(maps.Keys(carry)) {
			lines = append(lines, fmt.Sprintf("context %q (%s)", name, guardNames(carry[name])))
		}
		msg += "\n\nSpar will copy the protection to:\n" + clip(strings.Join(lines, "\n"), maxDialogValue)
	} else {
		msg += "\n\nNo context takes over the protection."
	}
	if err := c.confirm("Change cluster protection?", msg); err != nil {
		return nil, err
	}
	return carry, nil
}

// bindGuards records carry's guards for the named contexts of path before the
// write that introduces them, so no reload ever lists them untagged. Each
// change is persisted and audited; a binding stays if the write then fails,
// which only adds a guard. Callers hold c.saveMu.
func (c *Core) bindGuards(path string, carry map[string]config.ClusterTags) error {
	if len(carry) == 0 {
		return nil
	}
	loaded := c.clusters.List()
	// The same file may be listed under several paths (symlinks).
	for _, file := range c.clusters.KubeconfigFiles() {
		if !sameFile(file, path) {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(carry)) {
			id, prev := name, config.ClusterTags{}
			for _, info := range loaded {
				if info.Name == name && sameFile(info.File, file) {
					id, prev = info.ID, info.Tags
				}
			}
			err := c.clusters.BindTags(file, name, carry[name], func(cfg *config.Config) error { return cfg.Save(c.dir) })
			c.recordEntry(audit.Entry{Cluster: id, Verb: "set-tags", Detail: "copied by kubeconfig edit: " + tagChange(prev, addGuards(prev, carry[name]))}, err)
			if err != nil {
				return apierr.New(apierr.Internal, "kubeconfig not saved: cluster protection could not be copied: %v", err)
			}
		}
	}
	return nil
}

// An AI policy set to less than any guards what leaves the cluster.
func guarded(t config.ClusterTags) bool {
	return t.ReadOnly || t.Production || t.AIPolicy != "" && t.AIPolicy != config.AIPolicyAny
}

// addGuards is t with the guards of add; the colour stays t's.
func addGuards(t, add config.ClusterTags) config.ClusterTags {
	t.ReadOnly = t.ReadOnly || add.ReadOnly
	t.Production = t.Production || add.Production
	t.RestrictAI(add)
	return t
}

func guardNames(t config.ClusterTags) string {
	var out []string
	if t.ReadOnly {
		out = append(out, "read-only")
	}
	if t.Production {
		out = append(out, "production")
	}
	if t.AIPolicy != "" && t.AIPolicy != config.AIPolicyAny {
		out = append(out, "AI "+t.AIPolicy)
	}
	return strings.Join(out, ", ")
}

func serverOf(cfg *clientcmdapi.Config, context string) string {
	if ctx := cfg.Contexts[context]; ctx != nil {
		if cl := cfg.Clusters[ctx.Cluster]; cl != nil {
			return cl.Server
		}
	}
	return ""
}

// normalizeServer makes spellings of one API server URL compare equal: case
// of scheme and host, the default port and a trailing slash.
func normalizeServer(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" {
		return strings.TrimRight(s, "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if port == "" {
		port = "443"
		if scheme == "http" {
			port = "80"
		}
	}
	return scheme + "://" + host + ":" + port + strings.TrimRight(u.Path, "/")
}

// sameFile reports whether a and b name one file, through any symlinks.
func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}
