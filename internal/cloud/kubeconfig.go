package cloud

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/SeptBlast/spar/internal/cluster"
)

const (
	// extensionName marks, on a context, which discovery wrote it.
	extensionName = "spar.dev/cloud"
	execAPI       = "client.authentication.k8s.io/v1beta1"
	gkeHint       = "Install gke-gcloud-auth-plugin for use with kubectl by following " +
		"https://cloud.google.com/kubernetes-engine/docs/how-to/cluster-access-for-kubectl#install_plugin"
)

// Dir is the directory of Spar-managed kubeconfigs under Spar's home.
func Dir(home string) string { return filepath.Join(home, "kubeconfigs") }

// File is the kubeconfig of provider. Its name never carries cloud data.
func File(home, provider string) string { return filepath.Join(Dir(home), provider+".yaml") }

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// validServer accepts an https URL of a plain host or address.
func validServer(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	if u.Path != "" && u.Path != "/" {
		return false
	}
	host := u.Hostname()
	return hostRe.MatchString(host) || strings.Contains(host, ":") && strings.Trim(host, "0123456789abcdefABCDEF:.") == ""
}

func validCA(b []byte) bool {
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "CERTIFICATE" {
		return false
	}
	_, err := x509.ParseCertificate(block.Bytes)
	return err == nil
}

// setEndpoint stores the server and CA a cloud reported, or why not.
func (cl *Cluster) setEndpoint(server, caBase64 string) {
	ca, err := base64.StdEncoding.DecodeString(caBase64)
	if !validServer(server) || err != nil || !validCA(ca) {
		cl.Unsupported = "has no usable server address and CA certificate yet (is it still being created?)"
		return
	}
	cl.Server, cl.CA = server, ca
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// execFor is the credential plugin the vendor's own tool would configure.
func execFor(cl Cluster) *clientcmdapi.ExecConfig {
	e := &clientcmdapi.ExecConfig{APIVersion: execAPI, InteractiveMode: clientcmdapi.IfAvailableExecInteractiveMode}
	switch cl.Provider {
	case AWS: // aws eks update-kubeconfig
		e.Command = "aws"
		e.Args = []string{"--region", cl.Location, "eks", "get-token", "--cluster-name", cl.Name, "--output", "json"}
		if cl.Scope != "" {
			e.Env = []clientcmdapi.ExecEnvVar{{Name: "AWS_PROFILE", Value: cl.Scope}}
		}
	case GCP: // gcloud container clusters get-credentials
		e.Command = gkePlugin
		e.InstallHint = gkeHint
		e.ProvideClusterInfo = true
	default: // kubelogin convert-kubeconfig -l azurecli
		e.Command = kubelogin
		e.Args = []string{"get-token", "--login", "azurecli", "--server-id", cl.serverID}
		e.InstallHint = "Install kubelogin: https://azure.github.io/kubelogin/install.html"
	}
	return e
}

// origin is the extension Spar keeps on a context it wrote.
type origin struct {
	Provider string `json:"provider"`
	Scope    string `json:"scope"`
	Location string `json:"location"`
	Name     string `json:"name"`
	ID       string `json:"id"`
}

func originOf(c *clientcmdapi.Context) (origin, bool) {
	var o origin
	u, ok := c.Extensions[extensionName].(*runtime.Unknown)
	if !ok || json.Unmarshal(u.Raw, &o) != nil || o.ID == "" {
		return origin{}, false
	}
	return o, true
}

// Load reads a managed kubeconfig; a missing file is an empty one. A file
// that does not parse is an error: it is never overwritten.
func Load(path string) (*clientcmdapi.Config, error) {
	cfg, _, err := cluster.ReadManaged(path)
	return cfg, err
}

// State says whether a discovered cluster is already in cfg.
type State string

// The states of a discovered cluster.
const (
	New     State = "new"
	Added   State = "added"
	Changed State = "changed"
)

// find is the context of cfg holding cl: the one Spar wrote for it (whatever
// it is called now), else an unmarked one of the same name and server.
func find(cfg *clientcmdapi.Config, cl Cluster) (string, bool) {
	var names []string
	for name, c := range cfg.Contexts {
		if o, ok := originOf(c); ok && o.Provider == cl.Provider && o.ID == cl.ID {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		slices.Sort(names)
		if slices.Contains(names, cl.Context) {
			return cl.Context, true
		}
		return names[0], true
	}
	if c := cfg.Contexts[cl.Context]; c != nil {
		if _, marked := originOf(c); !marked && cfg.Clusters[c.Cluster] != nil && cfg.Clusters[c.Cluster].Server == cl.Server {
			return cl.Context, true
		}
	}
	return "", false
}

// Change is one difference Put would make to an existing entry.
type Change struct {
	Text string
	// Credentials is true when the credential command or profile changes.
	Credentials bool
}

// commandLine is how a credential plugin is run, for people to read.
func commandLine(e *clientcmdapi.ExecConfig) string {
	var parts []string
	for _, v := range e.Env {
		parts = append(parts, v.Name+"="+v.Value)
	}
	return strings.Join(append(append(parts, e.Command), e.Args...), " ")
}

// SignIn names, briefly, how a context for cl gets its credentials.
func SignIn(cl Cluster) string {
	switch cl.Provider {
	case AWS:
		if cl.Scope == "" {
			return "aws eks get-token (the CLI's default profile)"
		}
		return "aws eks get-token, profile " + cl.Scope
	case GCP:
		return gkePlugin
	default:
		return kubelogin + " (your az login)"
	}
}

// profile splits AWS_PROFILE off an exec entry's environment.
func profile(e *clientcmdapi.ExecConfig) (string, []clientcmdapi.ExecEnvVar) {
	name := "the CLI's default"
	var rest []clientcmdapi.ExecEnvVar
	for _, v := range e.Env {
		if v.Name == "AWS_PROFILE" {
			name = v.Value
			continue
		}
		rest = append(rest, v)
	}
	return name, rest
}

// Changes says what Put would change in cfg for cl; none for a new cluster.
// AKS has no CA before Credentials, so until then only its credential command
// is compared.
func Changes(cfg *clientcmdapi.Config, cl Cluster) []Change {
	name, ok := find(cfg, cl)
	if !ok || cl.Unsupported != "" {
		return nil
	}
	c := cfg.Contexts[name]
	server, user := cfg.Clusters[c.Cluster], cfg.AuthInfos[c.AuthInfo]
	complete := cl.Provider != Azure || len(cl.CA) > 0
	var out []Change
	add := func(credentials bool, format string, args ...any) {
		out = append(out, Change{Text: fmt.Sprintf(format, args...), Credentials: credentials})
	}
	switch {
	case server == nil:
		add(false, "its missing cluster entry is restored")
	case complete:
		if server.Server != cl.Server {
			add(false, "server changes from %q to %q", server.Server, cl.Server)
		}
		if !slices.Equal(server.CertificateAuthorityData, cl.CA) || server.CertificateAuthority != "" {
			add(false, "the CA certificate changes")
		}
		if server.InsecureSkipTLSVerify && len(cl.CA) > 0 {
			add(false, "certificate verification is turned back on")
		}
	}
	want := execFor(cl)
	if user == nil || user.Exec == nil {
		add(true, "will run %q", commandLine(want))
		return out
	}
	have := user.Exec
	if !complete {
		if have.Command != want.Command {
			add(true, "currently runs %q, will run %q", commandLine(have), want.Command)
		}
		return out
	}
	haveProfile, haveEnv := profile(have)
	wantProfile, wantEnv := profile(want)
	if cl.Provider == AWS && haveProfile != wantProfile {
		add(true, "currently uses profile %s, will use %s", haveProfile, wantProfile)
	}
	if have.Command != want.Command || !slices.Equal(have.Args, want.Args) || !slices.Equal(haveEnv, wantEnv) {
		add(true, "currently runs %q, will run %q", commandLine(have), commandLine(want))
	}
	return out
}

// StateOf compares cl with what cfg holds.
func StateOf(cfg *clientcmdapi.Config, cl Cluster) State {
	if _, ok := find(cfg, cl); !ok {
		return New
	}
	if len(Changes(cfg, cl)) > 0 {
		return Changed
	}
	return Added
}

// SameCluster reports whether a context of another kubeconfig names the
// cluster cl, whatever address it uses: by Spar's mark, by the vendor's
// context or cluster name (EKS ARN, gke_ name) or, for AKS, by the user name
// az writes.
func SameCluster(cfg *clientcmdapi.Config, context string, cl Cluster) bool {
	c := cfg.Contexts[context]
	if c == nil {
		return false
	}
	if o, ok := originOf(c); ok && o.Provider == cl.Provider && o.ID == cl.ID {
		return true
	}
	switch cl.Provider {
	case AWS, GCP:
		return context == cl.ID || c.Cluster == cl.ID
	default:
		suffix := "_" + cl.ResourceGroup + "_" + cl.Name
		return strings.EqualFold(c.AuthInfo, "clusterUser"+suffix) || strings.EqualFold(c.AuthInfo, "clusterAdmin"+suffix)
	}
}

// free reports whether name can hold a new context, cluster and user.
func free(cfg *clientcmdapi.Config, context, cluster, user string) bool {
	if cfg.Contexts[context] != nil {
		return false
	}
	for _, c := range cfg.Contexts {
		if c.Cluster == cluster || c.AuthInfo == user {
			return false
		}
	}
	return true
}

// names picks the context, cluster and user names of a new entry: the
// vendor's, made unique with the resource group and subscription when two
// AKS clusters share a name.
func names(cfg *clientcmdapi.Config, cl Cluster) (string, string, string) {
	suffixes := []string{""}
	userOf := func(context string) (string, string) { return context, context }
	if cl.Provider == Azure {
		suffixes = append(suffixes, "_"+cl.ResourceGroup, "_"+cl.ResourceGroup+"_"+cl.Scope)
		userOf = func(context string) (string, string) {
			return context, "clusterUser_" + cl.ResourceGroup + "_" + context
		}
	}
	for i := 0; ; i++ {
		suffix := "_" + strconv.Itoa(i)
		if i < len(suffixes) {
			suffix = suffixes[i]
		}
		context := cl.Context + suffix
		cluster, user := userOf(context)
		if free(cfg, context, cluster, user) {
			return context, cluster, user
		}
	}
}

// Put adds cl to cfg or updates its entry. An existing entry keeps its names,
// namespace (so its tags still apply) and whatever else the user added, such
// as proxy-url: only the server, the CA and the credential command are set.
// Nothing is removed. It returns the context name and whether it was already
// there.
func Put(cfg *clientcmdapi.Config, cl Cluster) (string, bool) {
	context, existed := find(cfg, cl)
	var clusterName, userName string
	var c *clientcmdapi.Context
	if existed {
		c = cfg.Contexts[context]
		clusterName, userName = c.Cluster, c.AuthInfo
	} else {
		context, clusterName, userName = names(cfg, cl)
		c = clientcmdapi.NewContext()
		c.Cluster, c.AuthInfo = clusterName, userName
		cfg.Contexts[context] = c
	}
	server := cfg.Clusters[clusterName]
	if server == nil {
		server = clientcmdapi.NewCluster()
		cfg.Clusters[clusterName] = server
	}
	server.Server, server.CertificateAuthorityData, server.CertificateAuthority = cl.Server, cl.CA, ""
	if len(cl.CA) > 0 {
		server.InsecureSkipTLSVerify = false // client-go refuses it with a CA
	}
	user := cfg.AuthInfos[userName]
	if user == nil {
		user = clientcmdapi.NewAuthInfo()
		cfg.AuthInfos[userName] = user
	}
	user.Exec = execFor(cl)
	raw, err := json.Marshal(origin{Provider: cl.Provider, Scope: cl.Scope, Location: cl.Location, Name: cl.Name, ID: cl.ID})
	if err == nil { // a struct of strings always encodes
		if c.Extensions == nil {
			c.Extensions = map[string]runtime.Object{}
		}
		c.Extensions[extensionName] = &runtime.Unknown{Raw: raw, ContentType: runtime.ContentTypeJSON}
	}
	return context, existed
}

// Gone names the contexts of cfg that r's search would have listed and did
// not. A partial listing reports none.
func Gone(cfg *clientcmdapi.Config, r Result) []string {
	if !r.complete {
		return nil
	}
	var out []string
	for name, c := range cfg.Contexts {
		o, ok := originOf(c)
		if !ok || o.Provider != r.Provider || o.Scope != r.Scope {
			continue
		}
		key := o.ID
		if r.Provider == AWS {
			if o.Location != r.Region {
				continue
			}
			key = o.Name
		}
		if !r.listed[key] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}
