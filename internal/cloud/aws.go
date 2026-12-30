package cloud

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/SeptBlast/spar/internal/apierr"
)

// describeParallel bounds the describe-cluster calls running at once.
const describeParallel = 4

func profileArgs(profile string, args ...string) []string {
	if profile != "" {
		args = append(args, "--profile", profile)
	}
	return args
}

func (c *Client) awsScopes(ctx context.Context) (Scopes, error) {
	out, err := c.run(ctx, awsCLI, "aws configure list-profiles", "configure", "list-profiles")
	if err != nil {
		return Scopes{}, err
	}
	def := os.Getenv("AWS_PROFILE")
	if def == "" {
		def = "default"
	}
	var s Scopes
	skipped := 0
	for line := range strings.SplitSeq(string(out), "\n") {
		name := strings.TrimSpace(line)
		switch {
		case name == "":
		case !profileRe.MatchString(name):
			skipped++
		default:
			s.Items = append(s.Items, Scope{Value: name, Label: name, Default: name == def})
		}
	}
	if skipped > 0 {
		s.Warnings = append(s.Warnings, "some profiles have names Spar cannot use (spaces or special characters) and are not listed")
	}
	return s, nil
}

func (c *Client) awsDiscover(ctx context.Context, t Target) (Result, error) {
	profile := t.Scope
	if profile == "" {
		// As aws eks update-kubeconfig does: pin the profile in effect.
		if p := os.Getenv("AWS_PROFILE"); profileRe.MatchString(p) {
			profile = p
		}
	}
	region := t.Region
	if region == "" {
		// Exit status 1 without a message is how an unset value looks.
		out, err := c.run(ctx, awsCLI, "aws configure get region", profileArgs(profile, "configure", "get", "region")...)
		if err != nil && apierr.As(err).Code != apierr.Internal {
			return Result{}, err
		}
		region = strings.TrimSpace(string(out))
		if !regionRe.MatchString(region) {
			return Result{}, apierr.New(apierr.Invalid, "the profile has no default region; pick a region")
		}
	}
	r := Result{Provider: AWS, Scope: profile, Region: region, listed: map[string]bool{}, complete: true}

	out, err := c.list(ctx, &r, awsCLI, "aws eks list-clusters",
		profileArgs(profile, "eks", "list-clusters", "--region", region, "--output", "json")...)
	if err != nil {
		return Result{}, err
	}
	var list struct {
		Clusters []string `json:"clusters"`
	}
	if err := decode("aws eks list-clusters", out, &list); err != nil {
		return Result{}, err
	}
	var names []string
	for _, n := range list.Clusters {
		if !eksNameRe.MatchString(n) {
			r.complete = false
			r.warn("skipped a cluster with an unusable name: %s", hostile(n))
			continue
		}
		r.listed[n] = true
		names = append(names, n)
	}
	names = capList(&r, names)

	found := make([]*Cluster, len(names))
	errs := make([]error, len(names))
	sem := make(chan struct{}, describeParallel)
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			found[i], errs[i] = c.describeEKS(ctx, profile, region, name)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return Result{}, cancelled("aws eks describe-cluster")
	}
	for i, cl := range found {
		if errs[i] != nil {
			r.warn("%s: %s", names[i], apierr.As(errs[i]).Message)
			continue
		}
		r.Clusters = append(r.Clusters, *cl)
	}
	// Every describe failing is the account's problem, not one cluster's.
	if len(r.Clusters) == 0 && len(names) > 0 {
		if i := slices.IndexFunc(errs, func(e error) bool { return e != nil }); i >= 0 {
			return Result{}, errs[i]
		}
	}
	return r, nil
}

func (c *Client) describeEKS(ctx context.Context, profile, region, name string) (*Cluster, error) {
	const what = "aws eks describe-cluster"
	out, err := c.run(ctx, awsCLI, what,
		profileArgs(profile, "eks", "describe-cluster", "--name", name, "--region", region, "--output", "json")...)
	if err != nil {
		return nil, err
	}
	var d struct {
		Cluster struct {
			Arn                  string `json:"arn"`
			Endpoint             string `json:"endpoint"`
			CertificateAuthority struct {
				Data string `json:"data"`
			} `json:"certificateAuthority"`
		} `json:"cluster"`
	}
	if err := decode(what, out, &d); err != nil {
		return nil, err
	}
	m := eksARNRe.FindStringSubmatch(d.Cluster.Arn)
	if m == nil || m[2] != region || m[3] != name {
		return nil, apierr.New(apierr.Invalid, "%s returned an ARN that does not match the cluster", what)
	}
	cl := &Cluster{
		Provider: AWS, Name: name, Scope: profile, Location: region,
		ID: d.Cluster.Arn, Context: d.Cluster.Arn,
	}
	cl.setEndpoint(d.Cluster.Endpoint, d.Cluster.CertificateAuthority.Data)
	return cl, nil
}
