package cloud

import (
	"context"
	"strings"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	gkePlugin = "gke-gcloud-auth-plugin"
	// gkeDNSDomain holds GKE's DNS endpoints, which have public certificates.
	gkeDNSDomain = ".gke.goog"
)

type gkeCluster struct {
	Name       string `json:"name"`
	Location   string `json:"location"`
	Zone       string `json:"zone"`
	Endpoint   string `json:"endpoint"`
	MasterAuth struct {
		ClusterCaCertificate string `json:"clusterCaCertificate"`
	} `json:"masterAuth"`
	ControlPlaneEndpointsConfig *struct {
		DNSEndpointConfig *struct {
			Endpoint             string `json:"endpoint"`
			AllowExternalTraffic bool   `json:"allowExternalTraffic"`
		} `json:"dnsEndpointConfig"`
		IPEndpointsConfig *struct {
			Enabled bool `json:"enabled"` // omitted when false
		} `json:"ipEndpointsConfig"`
	} `json:"controlPlaneEndpointsConfig"`
}

// endpoint gives cl the address get-credentials would write (gcloud
// api_lib/container/util.py): the DNS endpoint when IP endpoints are turned
// off, or it has none, else the IP with the cluster's CA. It returns a warning.
func (g gkeCluster) endpoint(cl *Cluster) string {
	var dns string
	var external bool
	ipOff, noIPConfig := false, true
	if cfg := g.ControlPlaneEndpointsConfig; cfg != nil {
		if d := cfg.DNSEndpointConfig; d != nil {
			dns, external = d.Endpoint, d.AllowExternalTraffic
		}
		noIPConfig = cfg.IPEndpointsConfig == nil
		ipOff = !noIPConfig && !cfg.IPEndpointsConfig.Enabled
	}
	// An empty endpoint with IP endpoints on is a cluster still being made.
	useDNS := dns != "" && (ipOff || strings.HasSuffix(g.Endpoint, gkeDNSDomain) || g.Endpoint == "" && noIPConfig)
	if !useDNS {
		server := g.Endpoint
		if server != "" {
			server = "https://" + server
		}
		cl.setEndpoint(server, g.MasterAuth.ClusterCaCertificate)
		return ""
	}
	server := "https://" + dns
	if !validServer(server) || !strings.HasSuffix(dns, gkeDNSDomain) {
		cl.Unsupported = "has an unusable DNS endpoint"
		return ""
	}
	// No CA: the endpoint's certificate is checked against the system roots.
	cl.Server = server
	if !external {
		return cl.Name + ": only its DNS endpoint is enabled, and it does not allow external traffic " +
			"(allowExternalTraffic is false): connecting works only from a network that can reach it"
	}
	return ""
}

// defaultProject is gcloud's configured project, "" when unset.
func (c *Client) defaultProject(ctx context.Context) (string, error) {
	out, err := c.run(ctx, gcloudCLI, "gcloud config get-value project", "config", "get-value", "project")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(string(out))
	if !projectRe.MatchString(p) {
		return "", nil // "(unset)" or nothing
	}
	return p, nil
}

func (c *Client) gcpScopes(ctx context.Context) (Scopes, error) {
	def, err := c.defaultProject(ctx)
	if err != nil {
		return Scopes{}, err
	}
	var s Scopes
	out, err := c.run(ctx, gcloudCLI, "gcloud projects list", "projects", "list", "--format=json")
	var projects []struct {
		ProjectID string `json:"projectId"`
		Name      string `json:"name"`
	}
	if err == nil {
		err = decode("gcloud projects list", out, &projects)
	}
	if err != nil {
		// Listing projects needs a permission many accounts lack; the default
		// project can still be searched.
		if def == "" || ctx.Err() != nil {
			return Scopes{}, err
		}
		s.Warnings = append(s.Warnings, apierr.As(err).Message)
	}
	seenDefault := false
	for _, p := range projects {
		if !projectRe.MatchString(p.ProjectID) {
			continue
		}
		label := p.ProjectID
		if p.Name != "" && p.Name != p.ProjectID {
			label += " (" + readable(p.Name) + ")"
		}
		seenDefault = seenDefault || p.ProjectID == def
		s.Items = append(s.Items, Scope{Value: p.ProjectID, Label: label, Default: p.ProjectID == def})
	}
	if def != "" && !seenDefault {
		s.Items = append([]Scope{{Value: def, Label: def, Default: true}}, s.Items...)
	}
	return s, nil
}

func (c *Client) gcpDiscover(ctx context.Context, t Target) (Result, error) {
	project := t.Scope
	if project == "" {
		p, err := c.defaultProject(ctx)
		if err != nil {
			return Result{}, err
		}
		if p == "" {
			return Result{}, apierr.New(apierr.Invalid, "gcloud has no default project; pick a project")
		}
		project = p
	}
	r := Result{Provider: GCP, Scope: project, listed: map[string]bool{}, complete: true}
	const what = "gcloud container clusters list"
	out, err := c.list(ctx, &r, gcloudCLI, what, "container", "clusters", "list", "--project="+project, "--format=json")
	if err != nil {
		return Result{}, err
	}
	var list []gkeCluster
	if err := decode(what, out, &list); err != nil {
		return Result{}, err
	}
	for _, g := range capList(&r, list) {
		location := g.Location
		if location == "" {
			location = g.Zone
		}
		if !gkeNameRe.MatchString(g.Name) || !gkeLocationRe.MatchString(location) {
			r.complete = false
			r.warn("skipped a cluster with an unusable name or location: %s", hostile(g.Name))
			continue
		}
		name := "gke_" + project + "_" + location + "_" + g.Name
		cl := Cluster{Provider: GCP, Name: g.Name, Scope: project, Location: location, ID: name, Context: name}
		if warning := g.endpoint(&cl); warning != "" {
			r.warn("%s", warning)
		}
		r.listed[name] = true
		r.Clusters = append(r.Clusters, cl)
	}
	if len(r.Clusters) > 0 && !onPath(gkePlugin) {
		r.warn("%s was not found on PATH; connecting will fail until it is installed (gcloud components install %s)", gkePlugin, gkePlugin)
	}
	return r, nil
}
