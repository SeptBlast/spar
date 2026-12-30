package cloud_test

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/cloud/cloudtest"
	"github.com/SeptBlast/spar/internal/cluster"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func codeOf(t *testing.T, err error) apierr.Code {
	t.Helper()
	require.Error(t, err)
	return apierr.As(err).Code
}

func discover(t *testing.T, target cloud.Target) cloud.Result {
	t.Helper()
	r, err := (&cloud.Client{}).Discover(t.Context(), target)
	require.NoError(t, err)
	return r
}

func TestEKSArgumentsAndVendorKubeconfig(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.EKS(ca)

	r := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	assert.Equal(t, [][]string{
		{"aws", "configure", "get", "region", "--profile", "work"},
		{"aws", "eks", "list-clusters", "--region", "ap-south-1", "--output", "json", "--profile", "work"},
		{"aws", "eks", "describe-cluster", "--name", "uat", "--region", "ap-south-1", "--output", "json", "--profile", "work"},
	}, f.Calls())
	require.Len(t, r.Clusters, 1)
	cl := r.Clusters[0]
	assert.Equal(t, cloudtest.ARN, cl.Context)
	assert.Equal(t, cloudtest.EKSServer, cl.Server)

	cfg := clientcmdapi.NewConfig()
	name, existed := cloud.Put(cfg, cl)
	assert.False(t, existed)
	assert.Equal(t, cloudtest.ARN, name)
	assert.Equal(t, cloudtest.ARN, cfg.Contexts[name].Cluster)
	assert.Equal(t, ca, cfg.Clusters[name].CertificateAuthorityData)
	user := cfg.AuthInfos[name]
	assert.Empty(t, user.Token)
	assert.Equal(t, "aws", user.Exec.Command)
	assert.Equal(t, []string{"--region", "ap-south-1", "eks", "get-token", "--cluster-name", "uat", "--output", "json"}, user.Exec.Args)
	assert.Equal(t, []clientcmdapi.ExecEnvVar{{Name: "AWS_PROFILE", Value: "work"}}, user.Exec.Env)
	assert.Equal(t, cluster.ProviderEKS, cluster.DetectProvider(cfg.Clusters[name].Server, name))
}

func TestEKSScopesMarkDefaultAndDropUnusableNames(t *testing.T) {
	f := cloudtest.New(t)
	f.EKS(cloudtest.CA(t))
	t.Setenv("AWS_PROFILE", "work")
	s, err := (&cloud.Client{}).Scopes(t.Context(), cloud.AWS)
	require.NoError(t, err)
	assert.Equal(t, []cloud.Scope{{Value: "default", Label: "default"}, {Value: "work", Label: "work", Default: true}}, s.Items)
	assert.Len(t, s.Warnings, 1)

	// Without a scope the profile in effect is pinned, as the AWS CLI does.
	r := discover(t, cloud.Target{Provider: cloud.AWS})
	assert.Equal(t, "work", r.Scope)
}

func TestEKSWithoutRegionAsksForOne(t *testing.T) {
	f := cloudtest.New(t)
	f.Fail("aws configure get region", "", 1)
	_, err := (&cloud.Client{}).Discover(t.Context(), cloud.Target{Provider: cloud.AWS})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.Contains(t, err.Error(), "pick a region")
}

func TestEKSDescribeFailures(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.EKS(ca)
	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":["uat","broken"]}`)
	f.Fail("aws eks describe-cluster --name broken --region ap-south-1 --output json --profile work", "An error occurred (AccessDeniedException)", 254)
	r := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	require.Len(t, r.Clusters, 1)
	require.Len(t, r.Warnings, 1)
	assert.Contains(t, r.Warnings[0], "broken: aws eks describe-cluster failed")

	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":["broken"]}`)
	_, err := (&cloud.Client{}).Discover(t.Context(), cloud.Target{Provider: cloud.AWS, Scope: "work"})
	assert.Equal(t, apierr.Forbidden, codeOf(t, err))
}

func TestEKSRefusesMismatchedARNAndBadEndpoint(t *testing.T) {
	f := cloudtest.New(t)
	f.EKS(cloudtest.CA(t))
	const describe = "aws eks describe-cluster --name uat --region ap-south-1 --output json --profile work"
	f.Out(describe, `{"cluster":{"arn":"arn:aws:eks:us-east-1:123456789012:cluster/other"}}`)
	_, err := (&cloud.Client{}).Discover(t.Context(), cloud.Target{Provider: cloud.AWS, Scope: "work"})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))

	f.Out(describe, `{"cluster":{"arn":"`+cloudtest.ARN+`","endpoint":"http://u:p@evil","certificateAuthority":{"data":"bm90"}}}`)
	r := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	require.Len(t, r.Clusters, 1)
	assert.Contains(t, r.Clusters[0].Unsupported, "no usable server address")
	assert.Empty(t, r.Clusters[0].Server)
}

func TestGKEArgumentsAndVendorKubeconfig(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.GKE(ca)
	r := discover(t, cloud.Target{Provider: cloud.GCP})
	assert.Equal(t, [][]string{
		{"gcloud", "config", "get-value", "project"},
		{"gcloud", "container", "clusters", "list", "--project=proj-one", "--format=json"},
	}, f.Calls())
	require.Len(t, r.Clusters, 1)
	assert.Contains(t, strings.Join(r.Warnings, " "), "gke-gcloud-auth-plugin was not found")

	cfg := clientcmdapi.NewConfig()
	name, _ := cloud.Put(cfg, r.Clusters[0])
	assert.Equal(t, "gke_proj-one_asia-south1_main", name)
	assert.Equal(t, "https://34.1.2.3", cfg.Clusters[name].Server)
	e := cfg.AuthInfos[name].Exec
	assert.Equal(t, "gke-gcloud-auth-plugin", e.Command)
	assert.True(t, e.ProvideClusterInfo)
	assert.Empty(t, e.Args)
	assert.Equal(t, cluster.ProviderGKE, cluster.DetectProvider(cfg.Clusters[name].Server, name))
}

func TestGKEScopes(t *testing.T) {
	f := cloudtest.New(t)
	f.GKE(cloudtest.CA(t))
	c := &cloud.Client{}
	s, err := c.Scopes(t.Context(), cloud.GCP)
	require.NoError(t, err)
	assert.Equal(t, []cloud.Scope{{Value: "proj-one", Label: "proj-one (One)", Default: true}, {Value: "proj-two", Label: "proj-two"}}, s.Items)

	// Listing projects needs a permission the default project does not.
	f.Fail("gcloud projects list --format=json", "PERMISSION_DENIED", 1)
	s, err = c.Scopes(t.Context(), cloud.GCP)
	require.NoError(t, err)
	assert.Equal(t, []cloud.Scope{{Value: "proj-one", Label: "proj-one", Default: true}}, s.Items)
	assert.Len(t, s.Warnings, 1)
}

func TestGKEWithoutDefaultProject(t *testing.T) {
	f := cloudtest.New(t)
	f.Out("gcloud config get-value project", "(unset)\n")
	_, err := (&cloud.Client{}).Discover(t.Context(), cloud.Target{Provider: cloud.GCP})
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
}

func TestAKSArgumentsAndKubelogin(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.AKS(ca)
	c := &cloud.Client{}
	r := discover(t, cloud.Target{Provider: cloud.Azure})
	require.Len(t, r.Clusters, 2)
	prod, legacy := r.Clusters[0], r.Clusters[1]
	assert.Contains(t, legacy.Unsupported, "local accounts")
	assert.Equal(t, apierr.Invalid, codeOf(t, c.Credentials(t.Context(), &legacy)))

	require.NoError(t, c.Credentials(t.Context(), &prod))
	sub := cloudtest.Subscription
	assert.Equal(t, [][]string{
		{"az", "account", "show", "--output", "json"},
		{"az", "aks", "list", "--subscription", sub, "--output", "json"},
		{"az", "aks", "get-credentials", "--subscription", sub, "--resource-group", "rg1", "--name", "prod", "--file", "-", "--only-show-errors"},
	}, f.Calls())
	assert.False(t, slices.ContainsFunc(f.Calls(), func(a []string) bool { return slices.Contains(a, "--admin") }))

	cfg := clientcmdapi.NewConfig()
	name, _ := cloud.Put(cfg, prod)
	assert.Equal(t, "prod", name)
	user := cfg.AuthInfos["clusterUser_rg1_prod"]
	require.NotNil(t, user)
	assert.Equal(t, "kubelogin", user.Exec.Command)
	assert.Equal(t, []string{"get-token", "--login", "azurecli", "--server-id", cloudtest.AKSServerID}, user.Exec.Args)
	assert.Equal(t, cloudtest.AKSServer, cfg.Clusters["prod"].Server)
	assert.Equal(t, cluster.ProviderAKS, cluster.DetectProvider(cfg.Clusters["prod"].Server, name))

	s, err := c.Scopes(t.Context(), cloud.Azure)
	require.NoError(t, err)
	assert.Equal(t, []cloud.Scope{{Value: sub, Label: "Pay-As-You-Go (" + sub + ")", Default: true}}, s.Items)
}

// get-credentials output carrying a static credential must not be written.
func TestAKSStaticCredentialIsRefused(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.AKS(ca)
	r := discover(t, cloud.Target{Provider: cloud.Azure, Scope: cloudtest.Subscription})
	f.Out("az aks get-credentials --subscription "+cloudtest.Subscription+" --resource-group rg1 --name prod --file - --only-show-errors",
		`{"apiVersion":"v1","kind":"Config","current-context":"prod","clusters":[{"name":"prod","cluster":{"server":"`+cloudtest.AKSServer+
			`","certificate-authority-data":"`+b64(ca)+`"}}],"contexts":[{"name":"prod","context":{"cluster":"prod","user":"u"}}],"users":[{"name":"u","user":{"token":"s3cret"}}]}`)
	cl := r.Clusters[0]
	err := (&cloud.Client{}).Credentials(t.Context(), &cl)
	assert.Equal(t, apierr.Invalid, codeOf(t, err))
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestHostileNamesNeverReachACommand(t *testing.T) {
	f := cloudtest.New(t)
	f.EKS(cloudtest.CA(t))
	hostile := []string{`a"b`, "a\nb", "a; rm -rf /", "../../etc", "--profile", "$(id)"}
	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile work",
		`{"clusters":["a\"b","a\nb","a; rm -rf /","../../etc","--profile","$(id)"]}`)
	r := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	assert.Empty(t, r.Clusters)
	assert.Len(t, r.Warnings, len(hostile))
	assert.Len(t, f.Calls(), 2, "no describe for a rejected name")

	before := len(f.Calls())
	c := &cloud.Client{}
	for _, h := range hostile {
		for _, target := range []cloud.Target{
			{Provider: cloud.AWS, Scope: h}, {Provider: cloud.AWS, Region: h},
			{Provider: cloud.GCP, Scope: h}, {Provider: cloud.Azure, Scope: h},
		} {
			if target.Scope == "../../etc" && target.Provider == cloud.AWS {
				continue // a legal, harmless profile name
			}
			_, err := c.Discover(t.Context(), target)
			assert.Equal(t, apierr.Invalid, codeOf(t, err), "%+v", target)
		}
	}
	assert.Len(t, f.Calls(), before)
}

func TestHostileGKEAndAKSNamesAreSkipped(t *testing.T) {
	f := cloudtest.New(t)
	f.GKE(cloudtest.CA(t))
	f.AKS(cloudtest.CA(t))
	f.Out("gcloud container clusters list --project=proj-one --format=json", `[{"name":"x/../y","location":"asia-south1"},{"name":"ok","location":"a;b"}]`)
	f.Out("az aks list --subscription "+cloudtest.Subscription+" --output json",
		`[{"id":"`+cloudtest.AKSID+`","name":"prod;reboot","resourceGroup":"rg1","location":"centralindia"}]`)
	for _, p := range []string{cloud.GCP, cloud.Azure} {
		r := discover(t, cloud.Target{Provider: p})
		assert.Empty(t, r.Clusters, p)
		assert.NotEmpty(t, r.Warnings, p)
	}
}

func TestMissingCLIIsUnavailableWithHint(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := &cloud.Client{}
	for provider, hint := range map[string]string{cloud.AWS: "brew install awscli", cloud.GCP: "google-cloud-sdk", cloud.Azure: "brew install azure-cli"} {
		_, err := c.Scopes(t.Context(), provider)
		assert.Equal(t, apierr.Unavailable, codeOf(t, err), provider)
		assert.Contains(t, err.Error(), hint)
	}
}

func TestMalformedJSON(t *testing.T) {
	f := cloudtest.New(t)
	f.AKS(cloudtest.CA(t))
	f.Out("az account list --output json", `[{"id": sekret`)
	_, err := (&cloud.Client{}).Scopes(t.Context(), cloud.Azure)
	assert.Equal(t, apierr.Internal, codeOf(t, err))
	assert.Contains(t, err.Error(), "could not read")
	assert.NotContains(t, err.Error(), "sekret")
}

func TestFailuresAreClassifiedAndRedacted(t *testing.T) {
	f := cloudtest.New(t)
	c := &cloud.Client{}
	for stderr, code := range map[string]apierr.Code{
		"Error loading SSO Token: the SSO session has expired":   apierr.AuthExpired,
		"(AuthorizationFailed) The client does not have it":      apierr.Forbidden,
		"Could not connect to the endpoint URL: \"https://eks\"": apierr.Unreachable,
		"(ResourceNotFound) gone":                                apierr.NotFound,
		"boom":                                                   apierr.Internal,
	} {
		f.Fail("aws configure list-profiles", stderr, 255)
		_, err := c.Scopes(t.Context(), cloud.AWS)
		assert.Equal(t, code, codeOf(t, err), stderr)
	}

	secrets := []string{
		"eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln", "ya29.a0AfH6SMBx", "AKIAIOSFODNN7EXAMPLE",
		"wJalrXUtnFEMI/K7MDENG", "hunter2hunter2", "AbCdEf0123456789AbCdEf0123456789AbCdEf0123456789", "MIIBsecretkeymaterial",
	}
	f.Fail("aws configure list-profiles", "bad "+secrets[0]+" and "+secrets[1]+" key "+secrets[2]+
		"\naws_secret_access_key = "+secrets[3]+"\n\"accessToken\": \""+secrets[4]+"\"\nsig "+secrets[5]+
		"\n-----BEGIN PRIVATE KEY-----\n"+secrets[6]+"\n-----END PRIVATE KEY-----\n", 1)
	_, err := c.Scopes(t.Context(), cloud.AWS)
	require.Error(t, err)
	for _, s := range secrets {
		assert.NotContains(t, err.Error(), s)
	}
	assert.Contains(t, err.Error(), "[redacted]")
}

func TestTimeoutAndCancel(t *testing.T) {
	f := cloudtest.New(t)
	f.Out("aws configure list-profiles", "default\n")
	f.Hang("aws configure list-profiles", 30)

	start := time.Now()
	_, err := (&cloud.Client{Timeout: 200 * time.Millisecond}).Scopes(t.Context(), cloud.AWS)
	assert.Equal(t, apierr.Unreachable, codeOf(t, err))

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err = (&cloud.Client{}).Scopes(ctx, cloud.AWS)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	assert.Less(t, time.Since(start), 10*time.Second, "the children were ended too")
}

func TestOutputIsBounded(t *testing.T) {
	f := cloudtest.New(t)
	f.Out("aws configure list-profiles", strings.Repeat("p\n", 1000))
	_, err := (&cloud.Client{MaxOutput: 100}).Scopes(t.Context(), cloud.AWS)
	assert.Equal(t, apierr.Internal, codeOf(t, err))
	assert.Contains(t, err.Error(), "more than 100 bytes")
}

func TestPutUpdatesInPlaceAndNeverRemoves(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.EKS(ca)
	r := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	cl := r.Clusters[0]
	path := filepath.Join(t.TempDir(), "kubeconfigs", "eks.yaml")

	cfg, err := cloud.Load(path)
	require.NoError(t, err)
	assert.Equal(t, cloud.New, cloud.StateOf(cfg, cl))
	cloud.Put(cfg, cl)
	// The user renames the context and sets its namespace.
	cfg.Contexts["uat"] = cfg.Contexts[cloudtest.ARN]
	cfg.Contexts["uat"].Namespace = "team"
	delete(cfg.Contexts, cloudtest.ARN)
	cfg.Contexts["mine"] = &clientcmdapi.Context{Cluster: "c", AuthInfo: "u"}
	require.NoError(t, clientcmd.WriteToFile(*cfg, path))

	cfg, err = cloud.Load(path)
	require.NoError(t, err)
	assert.Equal(t, cloud.Added, cloud.StateOf(cfg, cl))
	cl.Server = "https://new.gr7.ap-south-1.eks.amazonaws.com"
	assert.Equal(t, cloud.Changed, cloud.StateOf(cfg, cl))
	name, existed := cloud.Put(cfg, cl)
	assert.Equal(t, "uat", name)
	assert.True(t, existed)
	assert.Equal(t, "team", cfg.Contexts["uat"].Namespace)
	assert.Equal(t, cl.Server, cfg.Clusters[cfg.Contexts["uat"].Cluster].Server)
	assert.Len(t, cfg.Contexts, 2)

	// The cluster disappears from the account: reported, not removed.
	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":[]}`)
	gone := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"})
	assert.Equal(t, []string{"uat"}, cloud.Gone(cfg, gone))
	assert.Len(t, cfg.Contexts, 2)
	// Another profile's search says nothing about it.
	f.Out("aws configure get region --profile other", "ap-south-1")
	f.Out("aws eks list-clusters --region ap-south-1 --output json --profile other", `{"clusters":[]}`)
	assert.Empty(t, cloud.Gone(cfg, discover(t, cloud.Target{Provider: cloud.AWS, Scope: "other"})))

}

func TestPutKeepsSameNamedAKSClustersApart(t *testing.T) {
	cfg := clientcmdapi.NewConfig()
	cl := cloud.Cluster{Provider: cloud.Azure, Name: "prod", Context: "prod", ID: "/a", ResourceGroup: "rg1", Server: "https://a", Scope: cloudtest.Subscription}
	first, _ := cloud.Put(cfg, cl)
	cl.ID, cl.ResourceGroup, cl.Server = "/b", "rg2", "https://b"
	second, existed := cloud.Put(cfg, cl)
	assert.False(t, existed)
	assert.Equal(t, []string{"prod", "prod_rg2"}, []string{first, second})
	assert.Equal(t, "https://a", cfg.Clusters[cfg.Contexts["prod"].Cluster].Server)
}

func TestLoadRefusesABrokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eks.yaml")
	require.NoError(t, os.WriteFile(path, []byte("{{"), 0o600))
	_, err := cloud.Load(path)
	assert.Equal(t, apierr.Conflict, codeOf(t, err))
	_, err = clientcmd.LoadFromFile(path)
	require.Error(t, err)
}

// M2: a re-add sets only the server, CA and credential command.
func TestPutKeepsTheUsersOwnFieldsAndReportsChanges(t *testing.T) {
	f, ca := cloudtest.New(t), cloudtest.CA(t)
	f.EKS(ca)
	cl := discover(t, cloud.Target{Provider: cloud.AWS, Scope: "work"}).Clusters[0]
	cfg := clientcmdapi.NewConfig()
	name, _ := cloud.Put(cfg, cl)
	cfg.Clusters[name].ProxyURL = "http://proxy:3128"
	cfg.Clusters[name].TLSServerName = "api.internal"
	cfg.AuthInfos[name].Impersonate = "auditor"
	assert.Empty(t, cloud.Changes(cfg, cl))
	assert.Equal(t, cloud.Added, cloud.StateOf(cfg, cl))

	cl.Server = "https://new.gr7.ap-south-1.eks.amazonaws.com"
	cl.Scope = "admin"
	changes := cloud.Changes(cfg, cl)
	require.Len(t, changes, 2)
	assert.Contains(t, changes[0].Text, "server changes from")
	assert.False(t, changes[0].Credentials)
	assert.Equal(t, cloud.Change{Text: "currently uses profile work, will use admin", Credentials: true}, changes[1])

	cloud.Put(cfg, cl)
	assert.Equal(t, "http://proxy:3128", cfg.Clusters[name].ProxyURL)
	assert.Equal(t, "api.internal", cfg.Clusters[name].TLSServerName)
	assert.Equal(t, "auditor", cfg.AuthInfos[name].Impersonate)
	assert.Equal(t, cl.Server, cfg.Clusters[name].Server)

	// A hand-edited command is named too.
	cfg.AuthInfos[name].Exec.Command = "my-wrapper"
	changes = cloud.Changes(cfg, cl)
	require.Len(t, changes, 1)
	assert.True(t, changes[0].Credentials)
	assert.Contains(t, changes[0].Text, "my-wrapper")
}

// C1: the address get-credentials would use, for each endpoint set-up.
func TestGKEEndpoints(t *testing.T) {
	ca := cloudtest.CA(t)
	const dns = "gke-abc123.asia-south1.gke.goog"
	auth := `,"masterAuth":{"clusterCaCertificate":"` + b64(ca) + `"}`
	dnsCfg := func(external bool, ip string) string {
		ext := ""
		if external {
			ext = `,"allowExternalTraffic":true`
		}
		return `,"controlPlaneEndpointsConfig":{"dnsEndpointConfig":{"endpoint":"` + dns + `"` + ext + `}` + ip + `}`
	}
	for name, tc := range map[string]struct {
		json        string
		server      string
		ca          bool
		warning     string
		unsupported string
	}{
		"IP only": {json: `"endpoint":"34.1.2.3"` + auth, server: "https://34.1.2.3", ca: true},
		"both":    {json: `"endpoint":"34.1.2.3"` + auth + dnsCfg(true, `,"ipEndpointsConfig":{"enabled":true}`), server: "https://34.1.2.3", ca: true},
		// enabled:false is omitted from the JSON.
		"DNS only":                 {json: `"name2":""` + auth + dnsCfg(true, `,"ipEndpointsConfig":{}`), server: "https://" + dns},
		"DNS name as the endpoint": {json: `"endpoint":"` + dns + `"` + auth + dnsCfg(true, `,"ipEndpointsConfig":{"enabled":false}`), server: "https://" + dns},
		"no IP config":             {json: `"name2":""` + auth + dnsCfg(true, ""), server: "https://" + dns},
		// IP endpoints on but no address yet: still being created, as gcloud says.
		"creating": {json: `"name2":""` + auth + dnsCfg(true, `,"ipEndpointsConfig":{"enabled":true}`), unsupported: "still being created"},
		"DNS closed to outside": {json: `"name2":""` + auth + dnsCfg(false, `,"ipEndpointsConfig":{}`), server: "https://" + dns,
			warning: "allowExternalTraffic is false"},
		// Without a CA only Google's own domain is trusted.
		"foreign DNS name": {json: `"controlPlaneEndpointsConfig":{"dnsEndpointConfig":{"endpoint":"evil.example.com"},"ipEndpointsConfig":{}}`,
			unsupported: "unusable DNS endpoint"},
		// An IP endpoint without a CA stays unusable.
		"IP without CA": {json: `"endpoint":"34.1.2.3"`, unsupported: "no usable server address"},
	} {
		t.Run(name, func(t *testing.T) {
			f := cloudtest.New(t)
			f.GKE(ca)
			f.Out("gcloud container clusters list --project=proj-one --format=json",
				`[{"name":"main","location":"asia-south1",`+tc.json+`}]`)
			r := discover(t, cloud.Target{Provider: cloud.GCP})
			require.Len(t, r.Clusters, 1)
			cl := r.Clusters[0]
			assert.Equal(t, tc.server, cl.Server)
			assert.Equal(t, tc.ca, len(cl.CA) > 0)
			if tc.unsupported != "" {
				assert.Contains(t, cl.Unsupported, tc.unsupported)
				return
			}
			assert.Empty(t, cl.Unsupported)
			if tc.warning != "" {
				assert.Contains(t, strings.Join(r.Warnings, " "), tc.warning)
			} else {
				assert.NotContains(t, strings.Join(r.Warnings, " "), "allowExternalTraffic")
			}
			cfg := clientcmdapi.NewConfig()
			context, _ := cloud.Put(cfg, cl)
			assert.Equal(t, tc.ca, len(cfg.Clusters[context].CertificateAuthorityData) > 0)
			assert.False(t, cfg.Clusters[context].InsecureSkipTLSVerify)
			assert.Equal(t, cloud.Added, cloud.StateOf(cfg, cl))
		})
	}
}

// I4: a listing with holes must not report live clusters as gone.
func TestPartialListingOffersNothingForRemoval(t *testing.T) {
	ca := cloudtest.CA(t)
	for _, tc := range []struct{ provider, command, empty string }{
		{cloud.GCP, "gcloud container clusters list --project=proj-one --format=json", `[]`},
		{cloud.AWS, "aws eks list-clusters --region ap-south-1 --output json --profile work", `{"clusters":[]}`},
		{cloud.Azure, "az aks list --subscription " + cloudtest.Subscription + " --output json", `[]`},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			f := cloudtest.New(t)
			f.EKS(ca)
			f.GKE(ca)
			f.AKS(ca)
			target := cloud.Target{Provider: tc.provider}
			if tc.provider == cloud.AWS {
				target.Scope = "work"
			}
			cfg := clientcmdapi.NewConfig()
			cloud.Put(cfg, discover(t, target).Clusters[0])

			f.Out(tc.command, tc.empty)
			assert.Len(t, cloud.Gone(cfg, discover(t, target)), 1)

			f.Fail(tc.command, "WARNING: The following zones did not respond: us-a. List results may be incomplete.\n", 0)
			r := discover(t, target)
			assert.Empty(t, cloud.Gone(cfg, r))
			assert.Contains(t, strings.Join(r.Warnings, " "), "partial list")
		})
	}
}

// I3.
func TestRedaction(t *testing.T) {
	f := cloudtest.New(t)
	for name, tc := range map[string]struct{ in, secret, keeps string }{
		"SAS signature": {"GET https://x.blob.core.windows.net/c?sv=2022&sig=aB3%2Fx9Qq7Lm%3D&se=1", "aB3%2Fx9Qq7Lm%3D", "se=1"},
		"URL userinfo":  {"cannot reach http://user:s3cretpass@proxy.corp:8080", "s3cretpass", "proxy.corp:8080"},
		"Authorization": {"Authorization: Basic dXNlcjpwYXNz", "dXNlcjpwYXNz", "Authorization:"},
		"AWS secret":    {"key wJalrXUtnFEMI/K7MDENG/bPxRfiCY1XAMPLEKEY used", "K7MDENG", "used"},
		"escaped JSON":  {`body {\"accessToken\": \"abcsecret\"} end`, "abcsecret", "accessToken"},
		"base64 run":    {"blob Zm9vYmFyMTIzNDU2Nzg5MEFCQ0RFRkdISUpLTE1OT1BRUlNUVVZXWFla+w== end", "Zm9vYmFy", "end"},
	} {
		f.Fail("aws configure list-profiles", tc.in, 1)
		_, err := (&cloud.Client{}).Scopes(t.Context(), cloud.AWS)
		message := apierr.As(err).Message
		assert.NotContains(t, message, tc.secret, name)
		assert.Contains(t, message, tc.keeps, name)
		assert.Contains(t, message, "[redacted]", name)
	}
	for _, path := range []string{
		"/Users/Devesh/work/StartupManch/google-cloud-sdk/lib/GoogleCloud2SDK",
		"/subscriptions/11111111-2222-3333-4444-555555555555/resourceGroups/MyRg1/providers/Microsoft.ContainerService",
		"projects/my-Proj1/locations/asiaSouth1/clusters/ProdClusterBlue2",
		"arn:aws:eks:ap-south-1:123456789012:cluster/ProdClusterBlue2InMumbaiRegionForPayments1",
		"arn:aws:sts::123456789012:assumed-role/AWSReservedSSO_AdministratorAccess_0123456789abcdef/dev.user",
		"arn:aws:iam::123456789012:role/eks/PlatformAdministratorsForProduction2",
		"arn:aws:iam::123456789012:user/ContinuousIntegrationDeployerForBlue2Stack",
	} {
		f.Fail("aws configure list-profiles", "not found: "+path, 1)
		_, err := (&cloud.Client{}).Scopes(t.Context(), cloud.AWS)
		assert.Contains(t, apierr.As(err).Message, path)
	}
}
