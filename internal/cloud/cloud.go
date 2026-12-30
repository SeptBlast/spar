package cloud

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/cluster"
)

// Providers, as cluster.DetectProvider names them.
const (
	AWS   = cluster.ProviderEKS
	GCP   = cluster.ProviderGKE
	Azure = cluster.ProviderAKS
)

// maxClusters bounds what one discovery returns.
const maxClusters = 500

// Cluster is one discovered managed cluster. Every field has been validated.
type Cluster struct {
	Provider string
	Name     string
	// Scope is the AWS profile ("" is the CLI's default), GCP project or
	// Azure subscription it was found in.
	Scope string
	// Location is the region or zone.
	Location      string
	ResourceGroup string
	// ID identifies the cluster to its cloud: the ARN, the gke_ name or the
	// lower-cased Azure resource ID.
	ID string
	// Context is the context name the vendor's own tool would use.
	Context string
	Server  string
	CA      []byte
	// Unsupported says why the cluster cannot be added; "" means it can.
	Unsupported string

	// serverID is kubelogin's argument (AKS, set by Credentials).
	serverID string
}

// Scope is one AWS profile, GCP project or Azure subscription.
type Scope struct {
	Value   string
	Label   string
	Default bool
}

// Scopes lists what can be searched.
type Scopes struct {
	Items    []Scope
	Warnings []string
}

// Result is one search of one scope (and, on AWS, one region).
type Result struct {
	Provider string
	// Scope and Region are what was actually searched.
	Scope, Region string
	Clusters      []Cluster
	Warnings      []string
	// listed holds every cluster the cloud named, including ones that could
	// not be read; complete says the listing was not cut short.
	listed   map[string]bool
	complete bool
}

// Target is what to search; empty fields mean the CLI's defaults.
type Target struct {
	Provider string
	Scope    string
	Region   string
}

var (
	// The first character is never "-", so no identifier can pass as a flag.
	profileRe      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+=:,/-]{0,127}$`)
	regionRe       = regexp.MustCompile(`^[a-z]{2,}(-[a-z]+)+-[0-9]{1,2}$`)
	eksNameRe      = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9_-]{0,99}$`)
	eksARNRe       = regexp.MustCompile(`^arn:aws(-[a-z]+)*:eks:([a-z0-9-]+):[0-9]{12}:cluster/([0-9A-Za-z][A-Za-z0-9_-]{0,99})$`)
	projectRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9.:-]{0,62}$`)
	gkeNameRe      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	gkeLocationRe  = regexp.MustCompile(`^[a-z]+-[a-z]+[0-9]+(-[a-z])?$`)
	subscriptionRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)
	resourceGrpRe  = regexp.MustCompile(`^[A-Za-z0-9_(][A-Za-z0-9_.()-]{0,89}$`)
	aksNameRe      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_-]{0,61}[A-Za-z0-9])?$`)
	locationRe     = regexp.MustCompile(`^[a-z0-9]{2,40}$`)
)

// hostile quotes a rejected identifier for a warning.
func hostile(s string) string {
	q := fmt.Sprintf("%q", s)
	if len(q) > 80 {
		q = q[:80] + "..."
	}
	return q
}

// Validate refuses a target that must not reach a command line.
func (t Target) Validate() error {
	var scope *regexp.Regexp
	switch t.Provider {
	case AWS:
		scope = profileRe
	case GCP:
		scope = projectRe
	case Azure:
		scope = subscriptionRe
	default:
		return apierr.New(apierr.Invalid, "unknown cloud provider %s", hostile(t.Provider))
	}
	if t.Scope != "" && !scope.MatchString(t.Scope) {
		return apierr.New(apierr.Invalid, "not a usable profile, project or subscription: %s", hostile(t.Scope))
	}
	if t.Region != "" && (t.Provider != AWS || !regionRe.MatchString(t.Region)) {
		return apierr.New(apierr.Invalid, "not an AWS region: %s", hostile(t.Region))
	}
	return nil
}

// Scopes lists the profiles, projects or subscriptions of provider.
func (c *Client) Scopes(ctx context.Context, provider string) (Scopes, error) {
	switch provider {
	case AWS:
		return c.awsScopes(ctx)
	case GCP:
		return c.gcpScopes(ctx)
	case Azure:
		return c.azureScopes(ctx)
	}
	return Scopes{}, apierr.New(apierr.Invalid, "unknown cloud provider %s", hostile(provider))
}

// Discover lists the clusters of one target.
func (c *Client) Discover(ctx context.Context, t Target) (Result, error) {
	if err := t.Validate(); err != nil {
		return Result{}, err
	}
	switch t.Provider {
	case AWS:
		return c.awsDiscover(ctx, t)
	case GCP:
		return c.gcpDiscover(ctx, t)
	default:
		return c.azureDiscover(ctx, t)
	}
}

// decode reads a command's JSON. Errors never quote the output.
func decode(what string, b []byte, into any) error {
	if err := json.Unmarshal(b, into); err != nil {
		return apierr.New(apierr.Internal, "%s printed output Spar could not read (not the expected JSON)", what)
	}
	return nil
}

func (r *Result) warn(format string, args ...any) {
	if len(r.Warnings) < 20 {
		r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
	}
}

// cap cuts names to maxClusters, marking the listing incomplete.
func capList[T any](r *Result, items []T) []T {
	if len(items) <= maxClusters {
		return items
	}
	r.complete = false
	r.warn("only the first %d of %d clusters are shown", maxClusters, len(items))
	return items[:maxClusters]
}
