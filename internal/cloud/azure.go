package cloud

import (
	"context"
	"net"
	"slices"
	"strings"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	kubelogin = "kubelogin"
	// aksServerID is the AAD application of managed AKS API servers.
	aksServerID = "6dae42f8-4368-4678-94ff-3960e28e3630"

	localAccounts = "uses local accounts (a client certificate or token), which Spar does not store; " +
		"run 'az aks get-credentials' yourself and add that kubeconfig"
)

type azAccount struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
}

func (c *Client) azureScopes(ctx context.Context) (Scopes, error) {
	const what = "az account list"
	out, err := c.run(ctx, azCLI, what, "account", "list", "--output", "json")
	if err != nil {
		return Scopes{}, err
	}
	var accounts []azAccount
	if err := decode(what, out, &accounts); err != nil {
		return Scopes{}, err
	}
	var s Scopes
	for _, a := range accounts {
		if !subscriptionRe.MatchString(a.ID) {
			continue
		}
		label := a.ID
		if name := readable(a.Name); name != "" {
			label = name + " (" + a.ID + ")"
		}
		s.Items = append(s.Items, Scope{Value: a.ID, Label: label, Default: a.IsDefault})
	}
	return s, nil
}

// resourceID splits .../subscriptions/<s>/resourcegroups/<g>/.../managedClusters/<n>.
func resourceID(id string) (subscription, group, name string) {
	parts := strings.Split(strings.Trim(id, "/"), "/")
	if len(parts) != 8 || !strings.EqualFold(parts[0], "subscriptions") || !strings.EqualFold(parts[2], "resourcegroups") {
		return "", "", ""
	}
	return parts[1], parts[3], parts[7]
}

func (c *Client) azureDiscover(ctx context.Context, t Target) (Result, error) {
	sub := t.Scope
	if sub == "" {
		const what = "az account show"
		out, err := c.run(ctx, azCLI, what, "account", "show", "--output", "json")
		if err != nil {
			return Result{}, err
		}
		var a azAccount
		if err := decode(what, out, &a); err != nil {
			return Result{}, err
		}
		if !subscriptionRe.MatchString(a.ID) {
			return Result{}, apierr.New(apierr.Invalid, "az has no current subscription; pick a subscription")
		}
		sub = a.ID
	}
	r := Result{Provider: Azure, Scope: sub, listed: map[string]bool{}, complete: true}
	const what = "az aks list"
	out, err := c.list(ctx, &r, azCLI, what, "aks", "list", "--subscription", sub, "--output", "json")
	if err != nil {
		return Result{}, err
	}
	var list []struct {
		ID            string    `json:"id"`
		Name          string    `json:"name"`
		ResourceGroup string    `json:"resourceGroup"`
		Location      string    `json:"location"`
		Fqdn          string    `json:"fqdn"`
		PrivateFqdn   string    `json:"privateFqdn"`
		AadProfile    *struct{} `json:"aadProfile"`
	}
	if err := decode(what, out, &list); err != nil {
		return Result{}, err
	}
	for _, a := range capList(&r, list) {
		idSub, idGroup, idName := resourceID(a.ID)
		if !aksNameRe.MatchString(a.Name) || !resourceGrpRe.MatchString(a.ResourceGroup) || !locationRe.MatchString(a.Location) ||
			!strings.EqualFold(idSub, sub) || !strings.EqualFold(idGroup, a.ResourceGroup) || !strings.EqualFold(idName, a.Name) {
			r.complete = false
			r.warn("skipped a cluster with an unusable name or resource ID: %s", hostile(a.Name))
			continue
		}
		cl := Cluster{
			Provider: Azure, Name: a.Name, Scope: sub, Location: a.Location, ResourceGroup: a.ResourceGroup,
			ID: strings.ToLower(a.ID), Context: a.Name,
		}
		fqdn := a.Fqdn
		if fqdn == "" {
			fqdn = a.PrivateFqdn
		}
		if server := "https://" + net.JoinHostPort(fqdn, "443"); validServer(server) {
			cl.Server = server // for display; Credentials reads the real one
		}
		if a.AadProfile == nil {
			cl.Unsupported = localAccounts
		}
		r.listed[cl.ID] = true
		r.Clusters = append(r.Clusters, cl)
	}
	if slices.ContainsFunc(r.Clusters, func(cl Cluster) bool { return cl.Unsupported == "" }) && !onPath(kubelogin) {
		r.warn("%s was not found on PATH; connecting will fail until it is installed (brew install Azure/kubelogin/kubelogin)", kubelogin)
	}
	return r, nil
}

// Credentials completes a cluster before it is written. Only AKS needs it:
// az aks list has no CA certificate, so the kubeconfig az prints is read for
// the server, the CA and kubelogin's arguments, and then discarded. --admin
// is never requested and nothing secret is kept.
func (c *Client) Credentials(ctx context.Context, cl *Cluster) error {
	if cl.Unsupported != "" {
		return apierr.New(apierr.Invalid, "%s %s", cl.Name, cl.Unsupported)
	}
	if cl.Provider != Azure {
		return nil
	}
	const what = "az aks get-credentials"
	out, err := c.run(ctx, azCLI, what, "aks", "get-credentials", "--subscription", cl.Scope,
		"--resource-group", cl.ResourceGroup, "--name", cl.Name, "--file", "-", "--only-show-errors")
	if err != nil {
		return err
	}
	cfg, err := clientcmd.Load(out)
	if err != nil {
		return apierr.New(apierr.Internal, "%s printed output Spar could not read (not a kubeconfig)", what)
	}
	current := cfg.Contexts[cfg.CurrentContext]
	if current == nil && len(cfg.Contexts) == 1 {
		for _, only := range cfg.Contexts {
			current = only
		}
	}
	if current == nil || cfg.Clusters[current.Cluster] == nil || cfg.AuthInfos[current.AuthInfo] == nil {
		return apierr.New(apierr.Internal, "%s printed a kubeconfig without a usable context", what)
	}
	server := cfg.Clusters[current.Cluster]
	if !validServer(server.Server) || !validCA(server.CertificateAuthorityData) {
		return apierr.New(apierr.Invalid, "%s returned an unusable server address or CA certificate", what)
	}
	user := cfg.AuthInfos[current.AuthInfo]
	// Only the server ID: kubelogin convert-kubeconfig leaves the tenant out
	// for --login azurecli, because az signed in with a managed identity
	// refuses it.
	var serverID string
	switch {
	case user.Exec != nil:
		serverID = flagValue(user.Exec.Args, "--server-id")
	case user.AuthProvider != nil && user.AuthProvider.Name == "azure":
		serverID = user.AuthProvider.Config["apiserver-id"]
	default:
		return apierr.New(apierr.Invalid, "%s %s", cl.Name, localAccounts)
	}
	if !subscriptionRe.MatchString(serverID) {
		serverID = aksServerID
	}
	cl.Server, cl.CA, cl.serverID = server.Server, server.CertificateAuthorityData, serverID
	return nil
}

func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}
