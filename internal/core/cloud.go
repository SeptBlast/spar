package core

// Cloud account discovery (spec §6.3): EKS, GKE and AKS through the user's own
// aws, gcloud and az. Nothing here runs except when one of these methods is
// called, which the UI does only on a button press; none of them dials a
// cluster (ADR 0008).

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/audit"
	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

const (
	// maxCloudFound bounds the discovered clusters remembered for CloudAdd.
	maxCloudFound = 5000
	// maxCloudRunID bounds the caller's id of a cancellable call.
	maxCloudRunID = 100
)

// CloudScope is one AWS profile, GCP project or Azure subscription.
type CloudScope struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Default bool   `json:"default"`
}

// CloudScopeList is what can be searched in one cloud.
type CloudScopeList struct {
	Items    []CloudScope `json:"items"`
	Warnings []string     `json:"warnings"`
}

// CloudDiscoverRequest searches one profile, project or subscription (and,
// for EKS, one region). Empty Scope and Region mean the CLI's defaults. ID,
// chosen by the caller, names the run for CloudCancel.
type CloudDiscoverRequest struct {
	ID       string `json:"id"`
	Provider string `json:"provider"` // "eks" | "gke" | "aks"
	Scope    string `json:"scope"`
	Region   string `json:"region"`
}

// CloudCluster is one discovered cluster. Key is what CloudAdd takes.
type CloudCluster struct {
	Key string `json:"key"`
	// ID names the cluster in its cloud: two keys with one ID (two AWS
	// profiles) cannot both be added.
	ID            string `json:"id"`
	Provider      string `json:"provider"`
	Name          string `json:"name"`
	Scope         string `json:"scope"`
	Location      string `json:"location"`
	ResourceGroup string `json:"resourceGroup,omitempty"`
	// Context is the context name it has, or would get.
	Context string `json:"context"`
	Server  string `json:"server"`
	// State is "new", "added" or "changed" (adding updates the entry).
	State string `json:"state"`
	// Changes is what adding would change in the existing entry;
	// CredentialChange is set when that includes the command or profile.
	Changes          []string `json:"changes,omitempty"`
	CredentialChange bool     `json:"credentialChange,omitempty"`
	// Unsupported says why it cannot be added.
	Unsupported string `json:"unsupported,omitempty"`
}

// CloudStale is a context Spar added earlier that the search no longer found.
// It is only reported; removing it is DeleteContext.
type CloudStale struct {
	Path    string `json:"path"`
	Context string `json:"context"`
}

// CloudDiscovery is the outcome of one CloudDiscover.
type CloudDiscovery struct {
	Provider string         `json:"provider"`
	Scope    string         `json:"scope"`
	Region   string         `json:"region"`
	Clusters []CloudCluster `json:"clusters"`
	Stale    []CloudStale   `json:"stale"`
	Warnings []string       `json:"warnings"`
}

// CloudAddRequest adds discovered clusters as contexts.
type CloudAddRequest struct {
	ID   string   `json:"id"`
	Keys []string `json:"keys"`
}

// CloudAdded is one context written.
type CloudAdded struct {
	Key     string `json:"key"`
	Context string `json:"context"`
	Path    string `json:"path"`
	Updated bool   `json:"updated"`
}

// CloudFailure is one cluster that could not be added.
type CloudFailure struct {
	Key   string `json:"key"`
	Error string `json:"error"`
}

// CloudAddResult is the outcome of one CloudAdd.
type CloudAddResult struct {
	Added  []CloudAdded   `json:"added"`
	Failed []CloudFailure `json:"failed"`
}

var cloudGVR = resources.GVR{Resource: "cloudaccounts"}

func cloudKey(cl cloud.Cluster) string { return cl.Provider + "|" + cl.Scope + "|" + cl.ID }

// cloudRun scopes one CloudScopes, CloudDiscover or CloudAdd: CloudCancel,
// a reloaded page and Shutdown end it.
func (c *Core) cloudRun(ctx context.Context, id string) (context.Context, func(), error) {
	if id == "" || len(id) > maxCloudRunID {
		return nil, nil, apierr.New(apierr.Invalid, "a run id is required")
	}
	ctx, cancel := context.WithCancel(ctx)
	unhook := context.AfterFunc(c.ctx, cancel)
	c.cloudMu.Lock()
	defer c.cloudMu.Unlock()
	if _, busy := c.cloudRuns[id]; busy {
		unhook()
		cancel()
		return nil, nil, apierr.New(apierr.Conflict, "run id is already in use")
	}
	c.cloudRuns[id] = cancel
	return ctx, func() {
		unhook()
		cancel()
		c.cloudMu.Lock()
		delete(c.cloudRuns, id)
		c.cloudMu.Unlock()
	}, nil
}

func (c *Core) stopCloudRuns() {
	c.cloudMu.Lock()
	defer c.cloudMu.Unlock()
	for _, cancel := range c.cloudRuns {
		cancel()
	}
}

// CloudCancel stops a running cloud call, ending the command it runs. An
// unknown or finished id is not an error.
func (c *Core) CloudCancel(_ context.Context, id string) error {
	c.cloudMu.Lock()
	defer c.cloudMu.Unlock()
	if cancel := c.cloudRuns[id]; cancel != nil {
		cancel()
	}
	return nil
}

func (c *Core) recordCloud(verb, name, detail string, err error) {
	e := auditEntry(verb, stream.ObjectRef{GVR: cloudGVR, Name: name})
	e.Detail = detail
	c.recordEntry(e, err)
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// CloudScopes lists the AWS profiles, GCP projects or Azure subscriptions of
// the user's CLI. It runs the CLI; call it only on a user action.
func (c *Core) CloudScopes(ctx context.Context, id, provider string) (out CloudScopeList, err error) {
	defer func() {
		c.recordCloud("cloud-scopes", "", fmt.Sprintf("provider=%q found=%d", clip(provider, maxDetailLen), len(out.Items)), err)
	}()
	ctx, done, err := c.cloudRun(ctx, id)
	if err != nil {
		return CloudScopeList{}, err
	}
	defer done()
	s, err := c.cloud.Scopes(ctx, provider)
	if err != nil {
		return CloudScopeList{}, wrap(err)
	}
	out = CloudScopeList{Items: []CloudScope{}, Warnings: nonNilSlice(s.Warnings)}
	for _, i := range s.Items {
		out.Items = append(out.Items, CloudScope(i))
	}
	return out, nil
}

// CloudDiscover lists the clusters of one target with the user's own CLI
// credentials. It writes nothing and dials no cluster.
func (c *Core) CloudDiscover(ctx context.Context, req CloudDiscoverRequest) (out CloudDiscovery, err error) {
	defer func() {
		scope, region := out.Scope, out.Region
		if err != nil {
			scope, region = req.Scope, req.Region
		}
		c.recordCloud("cloud-discover", "", fmt.Sprintf("provider=%q scope=%q region=%q clusters=%d",
			clip(req.Provider, maxDetailLen), clip(scope, maxDetailLen), clip(region, maxDetailLen), len(out.Clusters)), err)
	}()
	ctx, done, err := c.cloudRun(ctx, req.ID)
	if err != nil {
		return CloudDiscovery{}, err
	}
	defer done()
	r, err := c.cloud.Discover(ctx, cloud.Target{Provider: req.Provider, Scope: req.Scope, Region: req.Region})
	if err != nil {
		return CloudDiscovery{}, wrap(err)
	}
	out = CloudDiscovery{
		Provider: r.Provider, Scope: r.Scope, Region: r.Region,
		Clusters: []CloudCluster{}, Stale: []CloudStale{}, Warnings: nonNilSlice(r.Warnings),
	}
	path := cloud.File(c.dir, r.Provider)
	have, lerr := cloud.Load(path)
	if lerr != nil {
		out.Warnings = append(out.Warnings, apierr.As(lerr).Message)
	}
	c.cloudMu.Lock()
	defer c.cloudMu.Unlock()
	if len(c.cloudFound)+len(r.Clusters) > maxCloudFound {
		clear(c.cloudFound)
	}
	for _, cl := range r.Clusters {
		key := cloudKey(cl)
		c.cloudFound[key] = cl
		item := CloudCluster{
			Key: key, ID: cl.ID, Provider: cl.Provider, Name: cl.Name, Scope: cl.Scope, Location: cl.Location,
			ResourceGroup: cl.ResourceGroup, Context: cl.Context, Server: cl.Server,
			State: string(cloud.New), Unsupported: cl.Unsupported,
		}
		if have != nil {
			item.State = string(cloud.StateOf(have, cl))
			if item.State != string(cloud.New) {
				item.Context, _ = cloud.Put(have.DeepCopy(), cl)
			}
			for _, ch := range cloud.Changes(have, cl) {
				item.Changes = append(item.Changes, ch.Text)
				item.CredentialChange = item.CredentialChange || ch.Credentials
			}
		}
		out.Clusters = append(out.Clusters, item)
	}
	if have != nil {
		for _, name := range cloud.Gone(have, r) {
			out.Stale = append(out.Stale, CloudStale{Path: path, Context: name})
		}
	}
	return out, nil
}

// CloudAdd writes clusters found by CloudDiscover to Spar's managed
// kubeconfigs and adds their folder as a kubeconfig source. Existing contexts
// are updated, none is removed, and nothing connects. Only what the CLI
// reported is written: the caller passes keys, never addresses or commands.
func (c *Core) CloudAdd(ctx context.Context, req CloudAddRequest) (out CloudAddResult, err error) {
	out = CloudAddResult{Added: []CloudAdded{}, Failed: []CloudFailure{}}
	defer func() {
		if err != nil {
			c.recordCloud("cloud-add", "", fmt.Sprintf("requested=%d", len(req.Keys)), err)
		}
	}()
	ctx, done, err := c.cloudRun(ctx, req.ID)
	if err != nil {
		return out, err
	}
	defer done()
	if len(req.Keys) == 0 || len(req.Keys) > maxCloudFound {
		return out, apierr.New(apierr.Invalid, "pick the clusters to add")
	}

	var picked, ready []cloud.Cluster
	ids := map[string]string{}
	for _, key := range slices.Compact(slices.Sorted(slices.Values(req.Keys))) {
		c.cloudMu.Lock()
		cl, ok := c.cloudFound[key]
		c.cloudMu.Unlock()
		if !ok {
			out.Failed = append(out.Failed, CloudFailure{Key: key, Error: "not discovered in this session; press Discover again"})
			continue
		}
		id := cl.Provider + "|" + cl.ID
		if other, twice := ids[id]; twice {
			return out, apierr.New(apierr.Invalid, "%s was picked twice, through %q and %q: one context can use only one of them",
				cl.Name, other, cl.Scope)
		}
		ids[id] = cl.Scope
		picked = append(picked, cl)
	}
	if err := c.checkAddSize(picked); err != nil {
		return out, err
	}
	for _, cl := range picked {
		key := cloudKey(cl)
		cerr := c.cloud.Credentials(ctx, &cl)
		if ctx.Err() != nil {
			return out, apierr.New(apierr.Conflict, "cancelled: nothing was added")
		}
		if cerr != nil {
			c.recordCloud("cloud-add", cl.Context, cloudDetail(cl), cerr)
			out.Failed = append(out.Failed, CloudFailure{Key: key, Error: apierr.As(cerr).Message})
			continue
		}
		ready = append(ready, cl)
	}
	if len(ready) == 0 {
		return out, nil
	}

	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	if c.stopping.Load() {
		return out, apierr.New(apierr.Conflict, "Spar is shutting down")
	}
	dir := cloud.Dir(c.dir)
	prev := c.clusters.Config()
	sourced := slices.ContainsFunc(configSources(prev, c.dir), func(s string) bool { return filepath.Clean(s) == dir })
	if !sourced {
		// Fail before writing contexts that would not be listed.
		if err := prev.Writable(); err != nil {
			return out, apierr.As(err)
		}
	}

	// Ask first, holding no kubeconfig lock: the dialog waits for the user.
	seen, preview := map[string][]byte{}, map[string]*clientcmdapi.Config{}
	for _, cl := range ready {
		path := cloud.File(c.dir, cl.Provider)
		if _, read := preview[path]; read {
			continue
		}
		if preview[path], seen[path], err = cluster.ReadManaged(path); err != nil {
			return out, err
		}
	}
	plan := planCloudAdd(c.dir, preview, ready)
	source := ""
	if !sourced {
		source = dir
	}
	message, err := cloudConfirmation(plan, source)
	if err != nil {
		return out, err
	}
	if err := c.confirm("Add cloud clusters?", message); err != nil {
		return out, err
	}
	if ctx.Err() != nil {
		return out, apierr.New(apierr.Conflict, "cancelled: nothing was added")
	}
	var written []CloudAdded
	var details []string
	// EditManaged refuses when a file is no longer what the dialog described.
	err = c.clusters.EditManaged(seen, func(cfgs map[string]*clientcmdapi.Config) error {
		for i, p := range planCloudAdd(c.dir, cfgs, ready) {
			if err := c.carryGuards(p.added.Path, p.added.Context, ready[i]); err != nil {
				return err
			}
			written = append(written, p.added)
			details = append(details, cloudDetail(ready[i]))
		}
		return nil
	})
	if err != nil {
		return out, wrap(err)
	}
	for i, a := range written {
		c.recordCloud("cloud-add", a.Context, fmt.Sprintf("%s file=%q updated=%t", details[i], a.Path, a.Updated), nil)
	}
	out.Added = written

	if sourced {
		return out, nil // EditManaged reloaded
	}
	// Read again: carrying guards over changed the configuration.
	next := c.clusters.Config()
	next.CloudKubeconfigs = true
	next.Clusters = nil // UpdateConfig keeps the stored ones
	err = c.clusters.UpdateConfig(next, func(cfg *config.Config) error { return cfg.Save(c.dir) })
	e := auditEntry("save-settings", stream.ObjectRef{GVR: resources.GVR{Resource: "settings"}})
	e.Detail = fmt.Sprintf("sources added %q", []string{dir})
	c.recordEntry(e, err)
	if err != nil {
		return out, apierr.As(err)
	}
	c.clusters.SetSources(configSources(next, c.dir))
	return out, nil
}

func cloudDetail(cl cloud.Cluster) string {
	return fmt.Sprintf("provider=%q scope=%q location=%q cluster=%q", cl.Provider, cl.Scope, cl.Location, cl.Name)
}

// plannedAdd is one cluster put into its kubeconfig.
type plannedAdd struct {
	added   CloudAdded
	changes []cloud.Change
	signIn  string
}

// planCloudAdd puts every cluster into its config of cfgs, keyed by path.
func planCloudAdd(home string, cfgs map[string]*clientcmdapi.Config, ready []cloud.Cluster) []plannedAdd {
	out := make([]plannedAdd, len(ready))
	for i, cl := range ready {
		path := cloud.File(home, cl.Provider)
		changes := cloud.Changes(cfgs[path], cl)
		name, updated := cloud.Put(cfgs[path], cl)
		out[i] = plannedAdd{
			added:   CloudAdded{Key: cloudKey(cl), Context: name, Path: path, Updated: updated},
			changes: changes, signIn: cloud.SignIn(cl),
		}
	}
	return out
}

// The confirmation dialog is a macOS alert, which does not scroll: it must
// stay short enough to be read whole.
const (
	maxDialogEntries = 25
	maxDialogRows    = 40
	dialogRowWidth   = 80
)

func errTooManyToConfirm() *apierr.Error {
	return apierr.New(apierr.Invalid, "too many new or changed clusters to show in one confirmation "+
		"(at most %d, fewer when their descriptions are long); add fewer at a time", maxDialogEntries)
}

// checkAddSize refuses, before anything slow runs, a pick that the
// confirmation could not show: the entries that are not already up to date.
func (c *Core) checkAddSize(picked []cloud.Cluster) error {
	files := map[string]*clientcmdapi.Config{}
	changing := 0
	for _, cl := range picked {
		if cl.Unsupported != "" {
			continue
		}
		path := cloud.File(c.dir, cl.Provider)
		cfg := files[path]
		if cfg == nil {
			var err error
			if cfg, err = cloud.Load(path); err != nil {
				return err
			}
			files[path] = cfg
		}
		if cloud.StateOf(cfg, cl) != cloud.Added {
			changing++
		}
	}
	if changing > maxDialogEntries {
		return errTooManyToConfirm()
	}
	return nil
}

// cloudConfirmation is the native dialog's text. Every new context and every
// change is listed in full, credential changes first; only entries that stay
// as they are get counted instead. An add too large to show that way is
// refused rather than cut.
func cloudConfirmation(plan []plannedAdd, source string) (string, error) {
	var credentials, others []string
	adds := map[string][]string{}
	unchanged := 0
	for _, p := range plan {
		if !p.added.Updated {
			adds[p.signIn] = append(adds[p.signIn], fmt.Sprintf("%q", p.added.Context))
			continue
		}
		var first, rest []string
		for _, ch := range p.changes {
			if ch.Credentials {
				first = append(first, ch.Text)
			} else {
				rest = append(rest, ch.Text)
			}
		}
		line := fmt.Sprintf("%q: %s", p.added.Context, strings.Join(append(slices.Clip(first), rest...), "; "))
		switch {
		case len(first) > 0:
			credentials = append(credentials, line)
		case len(rest) > 0:
			others = append(others, line)
		default:
			unchanged++
		}
	}
	lines := []string{"Spar will write these contexts to its kubeconfigs. Their commands run when you connect."}
	section := func(title string, entries []string) {
		if len(entries) > 0 {
			lines = append(append(lines, "", title), entries...)
		}
	}
	section("CHANGES HOW AN EXISTING CONTEXT SIGNS IN:", credentials)
	section("Update:", others)
	for _, signIn := range slices.Sorted(maps.Keys(adds)) {
		section("Add, signing in with "+signIn+":", adds[signIn])
	}
	if unchanged > 0 {
		lines = append(lines, "", fmt.Sprintf("Already up to date: %d", unchanged))
	}
	if source != "" {
		lines = append(lines, "", "New kubeconfig source:", source)
	}
	rows := 0
	for _, l := range lines {
		rows += 1 + len(l)/dialogRowWidth
	}
	if len(plan)-unchanged > maxDialogEntries || rows > maxDialogRows {
		return "", errTooManyToConfirm()
	}
	return strings.Join(lines, "\n"), nil
}

// carryGuards gives the context about to be written the guards of any loaded
// context for the same API server or the same cloud cluster (a private or DNS
// address differs), so discovery never opens an unguarded route to a
// protected cluster. Callers hold c.saveMu and the kubeconfig edit lock.
func (c *Core) carryGuards(path, name string, cl cloud.Cluster) error {
	var add config.ClusterTags
	var have config.ClusterTags
	id := name
	files := map[string]*clientcmdapi.Config{}
	sameCluster := func(info cluster.Info) bool {
		cfg, read := files[info.File]
		if !read {
			// An unreadable source is matched by server only.
			if content, err := c.clusters.ReadKubeconfig(info.File); err == nil {
				cfg, _ = clientcmd.Load([]byte(content))
			}
			files[info.File] = cfg
		}
		return cfg != nil && cloud.SameCluster(cfg, info.Name, cl)
	}
	for _, info := range c.clusters.List() {
		if info.Name == name && sameFile(info.File, path) {
			id, have = info.ID, info.Tags
		}
		if guarded(info.Tags) && (normalizeServer(info.Server) == normalizeServer(cl.Server) || sameCluster(info)) {
			add = addGuards(add, info.Tags)
		}
	}
	if addGuards(have, add).Equal(have) {
		return nil
	}
	err := c.clusters.BindTags(path, name, add, func(cfg *config.Config) error { return cfg.Save(c.dir) })
	c.recordEntry(audit.Entry{Cluster: id, Verb: "set-tags", Detail: "copied by cloud discovery: " + tagChange(have, addGuards(have, add))}, err)
	if err != nil {
		return apierr.New(apierr.Internal, "not added: cluster protection could not be copied: %v", err)
	}
	return nil
}
