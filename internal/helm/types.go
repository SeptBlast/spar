// Package helm wraps the Helm v4 SDK: releases of one cluster, chart
// repositories and charts. Core is its only caller and enforces the guards
// (read-only, production confirmation, audit); this package never decides
// when a cluster or the network is contacted.
package helm

import "time"

// Release is the latest revision of one release.
type Release struct {
	Namespace    string    `json:"namespace"`
	Name         string    `json:"name"`
	Revision     int       `json:"revision"`
	Status       string    `json:"status"`
	Chart        string    `json:"chart"`
	ChartVersion string    `json:"chartVersion"`
	AppVersion   string    `json:"appVersion"`
	Updated      time.Time `json:"updated"`
}

// ReleaseDetail is one revision of a release. Values are the user's own,
// ComputedValues those the templates saw. Secret values in Manifest are
// masked.
type ReleaseDetail struct {
	Release
	Description    string `json:"description"`
	Notes          string `json:"notes"`
	Values         string `json:"values"`
	ComputedValues string `json:"computedValues"`
	Manifest       string `json:"manifest"`
}

// Revision is one entry of a release's history.
type Revision struct {
	Release
	Description string `json:"description"`
}

// The kinds of change of an ObjectChange.
const (
	Added   = "added"
	Changed = "changed"
	Removed = "removed"
	// Kept is an object no longer in the manifest that Helm leaves in the
	// cluster because of its helm.sh/resource-policy.
	Kept = "kept"
)

// ObjectChange is one object of a rendered manifest that differs between two
// revisions. Current or New is empty when the object is added or removed.
type ObjectChange struct {
	// ID tells the changes of one comparison apart, also those of documents
	// with the same group, kind, namespace and name, and unreadable ones.
	ID         string `json:"id"`
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Change     string `json:"change"`
	Current    string `json:"current"`
	New        string `json:"new"`
}

// Diff compares two revisions of a release.
type Diff struct {
	From         int            `json:"from"`
	To           int            `json:"to"`
	FromValues   string         `json:"fromValues"`
	ToValues     string         `json:"toValues"`
	FromManifest string         `json:"fromManifest"`
	ToManifest   string         `json:"toManifest"`
	Changes      []ObjectChange `json:"changes"`
}

// Plan is what an install or upgrade would do. Risks lists the deletions and
// workloads scaled to zero, which need confirmation on production clusters.
type Plan struct {
	// Chart is the chart's name and ChartVersion the version rendered.
	Chart        string `json:"chart"`
	ChartVersion string `json:"chartVersion"`
	// Version, ChartDigest and Revision go back with the apply, so that it
	// installs what was previewed: the version to request (an OCI tag may
	// differ from ChartVersion), the sha256 of the chart archive, and the
	// release's latest revision (0 for an install).
	Version     string `json:"version"`
	ChartDigest string `json:"chartDigest"`
	Revision    int    `json:"revision"`
	// RevisionDeployed tells that revision apart from one of the same number
	// after an uninstall and reinstall.
	RevisionDeployed string         `json:"revisionDeployed"`
	Current          string         `json:"current"`
	New              string         `json:"new"`
	Changes          []ObjectChange `json:"changes"`
	Risks            []string       `json:"risks"`
	// Hooks are the chart's hook resources, which are not in the manifest,
	// and CRDs those of its crds/ directory an install creates if missing.
	Hooks []Hook   `json:"hooks"`
	CRDs  []string `json:"crds"`
}

// Hook is a resource the chart creates around an action.
type Hook struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Events []string `json:"events"`
}

// DefaultTimeoutSeconds bounds waiting when a request sets no timeout.
const DefaultTimeoutSeconds = 300

// InstallRequest installs a chart as a new release. Chart is "repo/name" of
// an added repository or an "oci://" reference; Version empty means latest.
type InstallRequest struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Release   string `json:"release"`
	Chart     string `json:"chart"`
	Version   string `json:"version"`
	// Values is the YAML of the user's values.
	Values            string `json:"values"`
	Wait              bool   `json:"wait"`
	TimeoutSeconds    int    `json:"timeoutSeconds"`
	RollbackOnFailure bool   `json:"rollbackOnFailure"`
	CreateNamespace   bool   `json:"createNamespace"`
	// Confirm must equal Release on a production cluster when the plan has
	// risks.
	Confirm string `json:"confirm"`
	// ChartDigest, Revision and RevisionDeployed are the preview's. When
	// ChartDigest is set the action is refused unless all still match.
	ChartDigest      string `json:"chartDigest"`
	Revision         int    `json:"revision"`
	RevisionDeployed string `json:"revisionDeployed"`
	// Action labels the revision this call creates.
	Action string `json:"-"`
}

// UpgradeRequest upgrades a release; see InstallRequest.
type UpgradeRequest struct {
	Cluster           string `json:"cluster"`
	Namespace         string `json:"namespace"`
	Release           string `json:"release"`
	Chart             string `json:"chart"`
	Version           string `json:"version"`
	Values            string `json:"values"`
	Wait              bool   `json:"wait"`
	TimeoutSeconds    int    `json:"timeoutSeconds"`
	RollbackOnFailure bool   `json:"rollbackOnFailure"`
	// ReuseValues merges Values over the current release's; ResetValues
	// uses Values alone over the chart's defaults. At most one is set.
	ReuseValues bool   `json:"reuseValues"`
	ResetValues bool   `json:"resetValues"`
	Confirm     string `json:"confirm"`
	// ChartDigest, Revision, RevisionDeployed and Action: see InstallRequest.
	ChartDigest      string `json:"chartDigest"`
	Revision         int    `json:"revision"`
	RevisionDeployed string `json:"revisionDeployed"`
	Action           string `json:"-"`
}

// UninstallOptions tunes an uninstall. On a production cluster Confirm must
// equal the release name.
type UninstallOptions struct {
	KeepHistory bool   `json:"keepHistory"`
	Confirm     string `json:"confirm"`
}

// RepoSpec is a chart repository to add.
type RepoSpec struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
	CAFile   string `json:"caFile"`
}

// Repo is an added chart repository, without its password.
type Repo struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Username string `json:"username"`
	// Updated is when the cached index was last downloaded.
	Updated time.Time `json:"updated"`
}

// ChartVersion is one chart of a repository's cached index.
type ChartVersion struct {
	Repo        string `json:"repo"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	AppVersion  string `json:"appVersion"`
	Description string `json:"description"`
}

// ChartRef names a chart: "repo/name" or "oci://...", and a version (empty:
// latest).
type ChartRef struct {
	Chart   string `json:"chart"`
	Version string `json:"version"`
}

// ChartInfo is what a chart's page shows.
type ChartInfo struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	AppVersion  string   `json:"appVersion"`
	Description string   `json:"description"`
	Readme      string   `json:"readme"`
	Values      string   `json:"values"`
	Versions    []string `json:"versions"`
}
