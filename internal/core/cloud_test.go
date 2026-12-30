package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/cloud/cloudtest"
	"github.com/SeptBlast/spar/internal/cluster"
	"github.com/SeptBlast/spar/internal/config"
)

// cloudFixture is a fixture with the fake cloud CLIs, scripted for one EKS,
// one GKE and two AKS clusters. Nothing is connected, and the fixture's
// kubeconfig is the default source.
func cloudFixture(t *testing.T) (*fixture, *cloudtest.Fake) {
	t.Helper()
	f := newFixtureWith(t, false)
	t.Setenv("KUBECONFIG", filepath.Join(f.dir, "kubeconfig"))
	fake, ca := cloudtest.New(t), cloudtest.CA(t)
	fake.EKS(ca)
	fake.GKE(ca)
	fake.AKS(ca)
	return f, fake
}

func cloudSearch(t *testing.T, f *fixture, provider, scope string) CloudDiscovery {
	t.Helper()
	d, err := f.core.CloudDiscover(context.Background(), CloudDiscoverRequest{ID: "d", Provider: provider, Scope: scope})
	require.NoError(t, err)
	return d
}

func keys(ds ...CloudDiscovery) []string {
	var out []string
	for _, d := range ds {
		for _, c := range d.Clusters {
			out = append(out, c.Key)
		}
	}
	return out
}

func listed(t *testing.T, f *fixture) map[string]cluster.Info {
	t.Helper()
	infos, err := f.core.ListClusters(context.Background())
	require.NoError(t, err)
	out := map[string]cluster.Info{}
	for _, i := range infos {
		out[i.Name] = i
	}
	return out
}

// Phase 2 acceptance criterion 8: discovery never runs without a click.
func TestCloudCLIsNeverRunWithoutACall(t *testing.T) {
	f, fake := cloudFixture(t)
	ctx := context.Background()
	_, err := f.core.ListClusters(ctx)
	require.NoError(t, err)
	_, err = f.core.GetSettings(ctx)
	require.NoError(t, err)
	_, err = f.core.ListKubeconfigFiles(ctx)
	require.NoError(t, err)
	require.NoError(t, f.core.FrontendReady(ctx))
	require.NoError(t, f.core.CloudCancel(ctx, "nothing"))

	t.Setenv("SPAR_HOME", f.dir)
	booted, shutdown, err := Bootstrap(ctx, nil, Options{})
	require.NoError(t, err)
	_, err = booted.ListClusters(ctx)
	require.NoError(t, err)
	shutdown()

	f.core.Shutdown(time.Second)
	assert.Empty(t, fake.Calls())
}

func TestCloudDiscoverAndAdd(t *testing.T) {
	f, fake := cloudFixture(t)
	ctx := context.Background()

	eks := cloudSearch(t, f, "eks", "work")
	gke := cloudSearch(t, f, "gke", "")
	aks := cloudSearch(t, f, "aks", "")
	assert.Equal(t, "ap-south-1", eks.Region)
	assert.Equal(t, "proj-one", gke.Scope)
	require.Len(t, eks.Clusters, 1)
	assert.Equal(t, "new", eks.Clusters[0].State)
	require.Len(t, aks.Clusters, 2)
	assert.NotEmpty(t, aks.Clusters[1].Unsupported)
	_, err := os.Stat(filepath.Join(f.dir, "kubeconfigs"))
	assert.True(t, os.IsNotExist(err), "discovery writes nothing")

	res, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(eks, gke, aks)})
	require.NoError(t, err)
	require.Len(t, res.Added, 3)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, res.Failed[0].Error, "local accounts")

	managed := filepath.Join(f.dir, "kubeconfigs")
	info, err := os.Stat(managed)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	for _, name := range []string{"eks.yaml", "gke.yaml", "aks.yaml"} {
		info, err := os.Stat(filepath.Join(managed, name))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
		cfg, err := clientcmd.LoadFromFile(filepath.Join(managed, name))
		require.NoError(t, err)
		for _, u := range cfg.AuthInfos {
			assert.Empty(t, u.Token+string(u.ClientCertificateData)+string(u.ClientKeyData)+u.Password)
			assert.NotNil(t, u.Exec)
		}
	}

	// The folder is a source; the default sources stay.
	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	assert.True(t, saved.CloudKubeconfigs)
	assert.Empty(t, saved.Kubeconfigs)
	got := listed(t, f)
	for name, provider := range map[string]string{
		cloudtest.ARN: "eks", "gke_proj-one_asia-south1_main": "gke", "prod": "generic", "dev": "generic",
	} {
		require.Contains(t, got, name)
		if name != "prod" { // the fixture's own "prod" shares the AKS name
			assert.Equal(t, provider, got[name].Provider, name)
		}
	}
	assert.Zero(t, f.dials.Load(), "adding never connects")

	// Again: updated in place, the source added once.
	eks = cloudSearch(t, f, "eks", "work")
	assert.Equal(t, "added", eks.Clusters[0].State)
	res, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(eks, eks)})
	require.NoError(t, err)
	require.Len(t, res.Added, 1)
	assert.True(t, res.Added[0].Updated)
	saved, err = config.Load(f.dir)
	require.NoError(t, err)
	assert.Empty(t, saved.Kubeconfigs)
	assert.Len(t, listed(t, f), len(got))

	var verbs []string
	for _, e := range f.audit.all() {
		verbs = append(verbs, e.Verb)
		b, err := json.Marshal(e)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "BEGIN CERTIFICATE")
		if e.Verb == "cloud-discover" && e.Result == "ok" {
			assert.Contains(t, e.Detail, "provider=")
			assert.Contains(t, e.Detail, "scope=")
		}
	}
	assert.Contains(t, verbs, "cloud-discover")
	assert.Contains(t, verbs, "cloud-add")
	assert.Contains(t, verbs, "save-settings")

	for _, call := range fake.Calls() {
		assert.NotContains(t, call, "update-kubeconfig")
		assert.NotContains(t, call, "--admin")
	}
}

func TestCloudRediscoveryReportsStaleContexts(t *testing.T) {
	f, fake := cloudFixture(t)
	ctx := context.Background()
	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(cloudSearch(t, f, "eks", "work"))})
	require.NoError(t, err)
	fake.Out("aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":[]}`)

	d := cloudSearch(t, f, "eks", "work")
	path := filepath.Join(f.dir, "kubeconfigs", "eks.yaml")
	assert.Equal(t, []CloudStale{{Path: path, Context: cloudtest.ARN}}, d.Stale)
	assert.Contains(t, listed(t, f), cloudtest.ARN, "never removed by itself")
	require.NoError(t, f.core.DeleteContext(ctx, path, cloudtest.ARN))
	assert.NotContains(t, listed(t, f), cloudtest.ARN)
}

// A discovered route to a protected API server takes over its protection.
func TestCloudAddCarriesServerGuards(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	kc := filepath.Join(f.dir, "kubeconfig")
	b, err := os.ReadFile(kc)
	require.NoError(t, err)
	cfg, err := clientcmd.Load(b)
	require.NoError(t, err)
	cfg.Clusters["prod"].Server = cloudtest.EKSServer
	require.NoError(t, clientcmd.WriteToFile(*cfg, kc))
	f.core.clusters.Reload()

	res, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(cloudSearch(t, f, "eks", "work"))})
	require.NoError(t, err)
	require.Len(t, res.Added, 1)
	assert.True(t, listed(t, f)[cloudtest.ARN].Tags.Production)
}

func TestCloudAddRefusesUnknownAndBadRequests(t *testing.T) {
	f, fake := cloudFixture(t)
	ctx := context.Background()
	res, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: []string{"eks|work|arn:made-up"}})
	require.NoError(t, err)
	assert.Empty(t, res.Added)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, res.Failed[0].Error, "press Discover")

	_, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a"})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	_, err = f.core.CloudDiscover(ctx, CloudDiscoverRequest{Provider: "eks"})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Empty(t, fake.Calls())
}

func TestCloudAddWritesNothingOverABrokenFile(t *testing.T) {
	f, _ := cloudFixture(t)
	path := filepath.Join(f.dir, "kubeconfigs", "eks.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("{{"), 0o600))

	d := cloudSearch(t, f, "eks", "work")
	assert.NotEmpty(t, d.Warnings)
	_, err := f.core.CloudAdd(context.Background(), CloudAddRequest{ID: "a", Keys: keys(d)})
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{{", string(b))
}

func TestCloudCancelEndsARun(t *testing.T) {
	for name, stop := range map[string]func(*fixture) error{
		"cancel":      func(f *fixture) error { return f.core.CloudCancel(context.Background(), "slow") },
		"page reload": func(f *fixture) error { return f.core.FrontendReady(context.Background()) },
		"shutdown":    func(f *fixture) error { f.core.Shutdown(time.Second); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			f, fake := cloudFixture(t)
			fake.Hang("aws configure list-profiles", 30)
			done := make(chan error, 1)
			go func() {
				_, err := f.core.CloudScopes(context.Background(), "slow", "eks")
				done <- err
			}()
			require.Eventually(t, func() bool { return len(fake.Calls()) == 1 }, 5*time.Second, 10*time.Millisecond)
			_, err := f.core.CloudScopes(context.Background(), "slow", "eks")
			assert.Equal(t, apierr.Conflict, codeOf(t, err), "one run per id")
			require.NoError(t, stop(f))
			select {
			case err := <-done:
				assert.Equal(t, apierr.Conflict, codeOf(t, err))
			case <-time.After(10 * time.Second):
				t.Fatal("the run was not ended")
			}
		})
	}
}

func TestCloudScopesAndUnavailableCLI(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	s, err := f.core.CloudScopes(ctx, "s", "eks")
	require.NoError(t, err)
	assert.Equal(t, []string{"default", "work"}, []string{s.Items[0].Value, s.Items[1].Value})

	t.Setenv("PATH", t.TempDir())
	_, err = f.core.CloudScopes(ctx, "s", "aks")
	assert.Equal(t, apierr.Unavailable, codeOf(t, err))
	entries := f.audit.all()
	last := entries[len(entries)-1]
	assert.Equal(t, "cloud-scopes", last.Verb)
	assert.Equal(t, "unavailable: a required command-line tool is not installed", last.Error)
}

// I2: one native dialog, before anything is written.
func TestCloudAddAsksFirst(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	found := keys(cloudSearch(t, f, "eks", "work"), cloudSearch(t, f, "gke", ""))
	managed := filepath.Join(f.dir, "kubeconfigs")

	f.confirms.deny = true
	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: found})
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
	_, err = os.Stat(managed)
	assert.True(t, os.IsNotExist(err), "nothing written")
	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	assert.Empty(t, saved.Kubeconfigs)
	entries := f.audit.all()
	last := entries[len(entries)-1]
	assert.Equal(t, "cloud-add", last.Verb)
	assert.Equal(t, "forbidden: cancelled by user", last.Error)

	f.confirms.deny = false
	asked := len(f.confirms.messages())
	_, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: found})
	require.NoError(t, err)
	messages := f.confirms.messages()
	require.Len(t, messages, asked+1, "one dialog")
	msg := messages[asked]
	for _, want := range []string{
		"Add, signing in with", cloudtest.ARN, "gke_proj-one_asia-south1_main", "aws eks get-token, profile work",
		"gke-gcloud-auth-plugin", "New kubeconfig source:\n" + managed,
	} {
		assert.Contains(t, msg, want)
	}
	assert.NotContains(t, msg, "Update:")
	assert.NotContains(t, msg, "CHANGES HOW")
}

// I1 and M3: a profile change is named in the dialog, the previous file is
// backed up, and one add cannot name a cluster twice.
func TestCloudAddWithTwoProfiles(t *testing.T) {
	f, fake := cloudFixture(t)
	ctx := context.Background()
	fake.Out("aws configure get region --profile admin", "ap-south-1")
	fake.Out("aws eks list-clusters --region ap-south-1 --output json --profile admin", `{"clusters":["uat"]}`)
	fake.Out("aws eks describe-cluster --name uat --region ap-south-1 --output json --profile admin",
		`{"cluster":{"arn":"`+cloudtest.ARN+`","endpoint":"`+cloudtest.EKSServer+`","certificateAuthority":{"data":"`+
			base64.StdEncoding.EncodeToString(cloudtest.CA(t))+`"}}}`)
	work := cloudSearch(t, f, "eks", "work")
	admin := cloudSearch(t, f, "eks", "admin")
	assert.Equal(t, work.Clusters[0].ID, admin.Clusters[0].ID)

	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(work, admin)})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, err.Error(), "picked twice")
	assert.Empty(t, f.confirms.messages())
	path := filepath.Join(f.dir, "kubeconfigs", "eks.yaml")
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))

	_, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(work)})
	require.NoError(t, err)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	admin = cloudSearch(t, f, "eks", "admin")
	assert.True(t, admin.Clusters[0].CredentialChange)
	assert.Contains(t, admin.Clusters[0].Changes, "currently uses profile work, will use admin")
	_, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(admin)})
	require.NoError(t, err)
	messages := f.confirms.messages()
	assert.Contains(t, messages[len(messages)-1], "currently uses profile work, will use admin")

	backups, err := filepath.Glob(path + ".bak.*")
	require.NoError(t, err)
	require.Len(t, backups, 1)
	b, err := os.ReadFile(backups[0])
	require.NoError(t, err)
	assert.Equal(t, before, b)
	assert.NotContains(t, strings.Join(slices.Collect(maps.Keys(listed(t, f))), " "), ".bak", "backups are not loaded")
}

// M7: protection follows the cluster, not only its address.
func TestCloudAddCarriesGuardsByClusterIdentity(t *testing.T) {
	for name, tc := range map[string]struct{ provider, scope, context, cluster, user, added string }{
		"EKS ARN as cluster name": {"eks", "work", "prod", cloudtest.ARN, "u", cloudtest.ARN},
		"gke_ context":            {"gke", "", "gke_proj-one_asia-south1_main", "prod", "u", "gke_proj-one_asia-south1_main"},
		"az user name":            {"aks", "", "prod", "prod", "clusterUser_rg1_prod", "prod"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := cloudFixture(t)
			ctx := context.Background()
			// The same cluster, protected, at a private address.
			kc := filepath.Join(f.dir, "kubeconfig")
			cfg, err := clientcmd.LoadFromFile(kc)
			require.NoError(t, err)
			entry := cfg.Contexts["prod"]
			delete(cfg.Contexts, "prod")
			server := cfg.Clusters["prod"]
			server.Server = "https://10.0.0.1"
			cfg.Clusters[tc.cluster] = server
			cfg.AuthInfos[tc.user] = cfg.AuthInfos["u"]
			entry.Cluster, entry.AuthInfo = tc.cluster, tc.user
			cfg.Contexts[tc.context] = entry
			require.NoError(t, clientcmd.WriteToFile(*cfg, kc))
			f.core.clusters.Reload()
			require.NoError(t, f.core.SetClusterTags(ctx, tc.context, config.ClusterTags{Production: true}))

			d := cloudSearch(t, f, tc.provider, tc.scope)
			res, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(d)[:1]})
			require.NoError(t, err)
			require.Len(t, res.Added, 1)
			infos, err := f.core.ListClusters(ctx)
			require.NoError(t, err)
			i := slices.IndexFunc(infos, func(c cluster.Info) bool { return c.File == res.Added[0].Path && c.Name == tc.added })
			require.GreaterOrEqual(t, i, 0)
			assert.True(t, infos[i].Tags.Production)
		})
	}
}

// N2: the cloud folder is a flag of its own, so the source list stays what
// the user wrote and the defaults stay dynamic.
func TestCloudFolderLeavesSourcesDynamic(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(cloudSearch(t, f, "eks", "work"))})
	require.NoError(t, err)
	managed := filepath.Join(f.dir, "kubeconfigs")
	s, err := f.core.GetSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, s.KubeconfigSources)
	assert.True(t, s.CloudKubeconfigs)
	assert.Equal(t, managed, s.CloudKubeconfigDir)

	// An unrelated save, then $KUBECONFIG moves: it is still followed.
	s.LogBufferLines = 5000
	require.NoError(t, f.core.SaveSettings(ctx, s))
	other := filepath.Join(f.dir, "other")
	b, err := os.ReadFile(filepath.Join(f.dir, "kubeconfig"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(other, []byte(strings.ReplaceAll(string(b), "name: dev", "name: moved")), 0o600))
	t.Setenv("KUBECONFIG", other)
	saved, err := config.Load(f.dir)
	require.NoError(t, err)
	assert.Empty(t, saved.Kubeconfigs)
	f.core.clusters.SetSources(configSources(saved, f.dir))
	assert.Contains(t, listed(t, f), "moved")
	assert.Contains(t, listed(t, f), cloudtest.ARN)

	// An edited list means what it says: a default line can be removed, and
	// the cloud folder is included regardless.
	s.KubeconfigSources = []string{filepath.Join(f.dir, "kubeconfig"), other}
	require.NoError(t, f.core.SaveSettings(ctx, s))
	s.KubeconfigSources = []string{other}
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.NotContains(t, listed(t, f), "dev")
	assert.Contains(t, listed(t, f), "moved")
	assert.Contains(t, listed(t, f), cloudtest.ARN)

	// Switching the folder off hides its contexts; on again asks first.
	s.CloudKubeconfigs = false
	require.NoError(t, f.core.SaveSettings(ctx, s))
	assert.NotContains(t, listed(t, f), cloudtest.ARN)
	s.CloudKubeconfigs = true
	f.confirms.deny = true
	assert.Equal(t, apierr.Forbidden, codeOf(t, f.core.SaveSettings(ctx, s)))
	msgs := f.confirms.messages()
	assert.Contains(t, msgs[len(msgs)-1], managed)
	assert.NotContains(t, listed(t, f), cloudtest.ARN)
}

// Bootstrap includes the cloud folder when the flag is set.
func TestBootstrapIncludesTheCloudFolder(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: keys(cloudSearch(t, f, "eks", "work"))})
	require.NoError(t, err)
	t.Setenv("SPAR_HOME", f.dir)
	booted, shutdown, err := Bootstrap(ctx, nil, Options{})
	require.NoError(t, err)
	defer shutdown()
	infos, err := booted.ListClusters(ctx)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(infos, func(i cluster.Info) bool { return i.Name == cloudtest.ARN }))
}

// plan builds n updated entries, each with the given changes.
func plan(n int, changes ...cloud.Change) []plannedAdd {
	var out []plannedAdd
	for i := range n {
		out = append(out, plannedAdd{
			added:   CloudAdded{Context: fmt.Sprintf("arn:aws:eks:ap-south-1:123456789012:cluster/c%03d", i), Updated: true},
			changes: changes,
		})
	}
	return out
}

// N1: a credential change is never cut off or left out of the dialog.
func TestCloudConfirmationNeverHidesACredentialChange(t *testing.T) {
	swap := cloud.Change{Text: "currently uses profile readonly, will use admin", Credentials: true}
	long := cloud.Change{Text: "server changes from " + strings.Repeat("x", 600) + " to y"}
	entries := plan(200)
	last := plan(1, long, swap)[0]
	last.added.Context = "zzz-last"
	entries = append(entries, last, plannedAdd{added: CloudAdded{Context: "brand-new"}, signIn: "gke-gcloud-auth-plugin"})
	msg, err := cloudConfirmation(entries, "")
	require.NoError(t, err)
	assert.Contains(t, msg, `"zzz-last": `+swap.Text+"; "+long.Text, "whole, credential change first")
	assert.Less(t, strings.Index(msg, swap.Text), strings.Index(msg, "brand-new"))
	assert.Contains(t, msg, "Already up to date: 200")
	assert.NotContains(t, msg, "cluster/c000", "unchanged entries are only counted")

	// Too much to show in full is refused, never cut.
	for name, big := range map[string][]plannedAdd{
		"many changes": plan(maxDialogEntries+1, swap),
		"long texts":   plan(10, long, swap),
	} {
		_, err := cloudConfirmation(big, "")
		assert.Equal(t, apierr.Invalid, codeOf(t, err), name)
	}
	msg, err = cloudConfirmation(plan(15, swap), "")
	require.NoError(t, err)
	assert.Equal(t, 15, strings.Count(msg, swap.Text), "every one is shown")
}

// N3, N4: no lock is held while the dialog is open, and a file that changes
// meanwhile is not overwritten.
func TestCloudAddDialogHoldsNoEditLock(t *testing.T) {
	f, _ := cloudFixture(t)
	ctx := context.Background()
	found := keys(cloudSearch(t, f, "eks", "work"))
	_, err := f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: found})
	require.NoError(t, err)
	path := filepath.Join(f.dir, "kubeconfigs", "eks.yaml")

	f.confirms.during = func() {
		done := make(chan error, 1)
		go func() { done <- f.core.SetContextNamespace(ctx, path, cloudtest.ARN, "during") }()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("a kubeconfig edit waits for the open dialog")
		}
	}
	_, err = f.core.CloudAdd(ctx, CloudAddRequest{ID: "a", Keys: found})
	f.confirms.during = nil
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	cfg, err := clientcmd.LoadFromFile(path)
	require.NoError(t, err)
	assert.Equal(t, "during", cfg.Contexts[cloudtest.ARN].Namespace)
}

// P2: an add the dialog could not show is refused before az fetches anything.
func TestCloudAddRefusesTooManyBeforeFetchingCredentials(t *testing.T) {
	f, fake := cloudFixture(t)
	var list []string
	for i := range maxDialogEntries + 1 {
		name := fmt.Sprintf("c%02d", i)
		list = append(list, `{"id":"/subscriptions/`+cloudtest.Subscription+
			`/resourcegroups/rg1/providers/Microsoft.ContainerService/managedClusters/`+name+
			`","name":"`+name+`","resourceGroup":"rg1","location":"centralindia","aadProfile":{}}`)
	}
	fake.Out("az aks list --subscription "+cloudtest.Subscription+" --output json", "["+strings.Join(list, ",")+"]")
	d := cloudSearch(t, f, "aks", "")
	require.Len(t, d.Clusters, maxDialogEntries+1)
	before := len(fake.Calls())

	_, err := f.core.CloudAdd(context.Background(), CloudAddRequest{ID: "a", Keys: keys(d)})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, err.Error(), fmt.Sprintf("at most %d", maxDialogEntries))
	assert.Len(t, fake.Calls(), before, "no az aks get-credentials")
	assert.Empty(t, f.confirms.messages())
}
