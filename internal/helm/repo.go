package helm

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"helm.sh/helm/v4/pkg/action"
	ci "helm.sh/helm/v4/pkg/chart"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/downloader"
	"helm.sh/helm/v4/pkg/getter"
	"helm.sh/helm/v4/pkg/helmpath"
	"helm.sh/helm/v4/pkg/registry"
	repo "helm.sh/helm/v4/pkg/repo/v1"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	// indexTimeout bounds an index download, which a UI call waits for.
	indexTimeout = 25 * time.Second
	// maxSearchResults caps Search.
	maxSearchResults = 500

	// UnreachableMessage starts the error of a repository or registry that
	// cannot be reached, which is not the cluster's.
	UnreachableMessage = "chart repository unreachable: "
)

var repoName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// Store is Spar's own Helm state under one directory: repositories.yaml
// (0600), the repository cache and the chart cache. The Helm CLI's
// configuration is never written; only its registry credentials are read,
// for OCI charts.
type Store struct {
	dir string
	// mu serialises changes to repositories.yaml.
	mu sync.Mutex
}

// NewStore is a Store in dir, created on first write.
func NewStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) file() string      { return filepath.Join(s.dir, "repositories.yaml") }
func (s *Store) repoCache() string { return filepath.Join(s.dir, "repository") }
func (s *Store) content() string   { return filepath.Join(s.dir, "content") }

func (s *Store) ensureDirs() error {
	for _, d := range []string{s.dir, s.repoCache(), s.content()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return apierr.New(apierr.Internal, "create helm directory: %v", err)
		}
		if err := os.Chmod(d, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit; 0700 is owner-only
			return apierr.New(apierr.Internal, "restrict helm directory: %v", err)
		}
	}
	return nil
}

func (s *Store) load() (*repo.File, error) {
	f, err := repo.LoadFile(s.file())
	if errors.Is(err, fs.ErrNotExist) {
		return repo.NewFile(), nil
	}
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "cannot read %s", s.file())
	}
	return f, nil
}

// save replaces repositories.yaml atomically; it holds credentials.
func (s *Store) save(f *repo.File) error {
	b, err := yaml.Marshal(f)
	if err != nil {
		return apierr.New(apierr.Internal, "encode repositories: %v", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".repositories-*") // mode 0600
	if err != nil {
		return apierr.New(apierr.Internal, "save repositories: %v", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // gone once renamed
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return apierr.New(apierr.Internal, "save repositories: %v", err)
	}
	if err := os.Rename(tmp.Name(), s.file()); err != nil {
		return apierr.New(apierr.Internal, "save repositories: %v", err)
	}
	return nil
}

func (s *Store) download(e *repo.Entry) error {
	r, err := repo.NewChartRepository(e, getter.Getters(getter.WithTimeout(indexTimeout)))
	if err != nil {
		return apierr.New(apierr.Invalid, "repository %s: %v", e.Name, err)
	}
	r.CachePath = s.repoCache()
	if _, err := r.DownloadIndexFile(); err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return apierr.New(apierr.Unreachable, "%s%s: %v", UnreachableMessage, e.Name, err)
		}
		return apierr.New(apierr.Invalid, "repository %s has no usable index: %v", e.Name, err)
	}
	return nil
}

// Repos lists the added repositories by name.
func (s *Store) Repos() ([]Repo, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	out := []Repo{}
	for _, e := range f.Repositories {
		r := Repo{Name: e.Name, URL: e.URL, Username: e.Username}
		if st, err := os.Stat(filepath.Join(s.repoCache(), helmpath.CacheIndexFile(e.Name))); err == nil {
			r.Updated = st.ModTime()
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Repo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// AddRepo downloads the repository's index once and, if it is valid, adds
// the repository.
func (s *Store) AddRepo(spec RepoSpec) error {
	if !repoName.MatchString(spec.Name) {
		return apierr.New(apierr.Invalid, "repository names are letters, digits, '.', '_' and '-'")
	}
	u, err := url.Parse(spec.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return apierr.New(apierr.Invalid, "the repository URL must be http:// or https://; OCI charts need no repository")
	}
	if u.User != nil {
		return apierr.New(apierr.Invalid, "give credentials in the username and password fields, not in the URL")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureDirs(); err != nil {
		return err
	}
	f, err := s.load()
	if err != nil {
		return err
	}
	if f.Has(spec.Name) {
		return apierr.New(apierr.Conflict, "repository %q already exists", spec.Name)
	}
	e := &repo.Entry{
		Name: spec.Name, URL: spec.URL, Username: spec.Username, Password: spec.Password,
		CAFile: spec.CAFile,
	}
	if err := s.download(e); err != nil {
		return err
	}
	f.Add(e)
	return s.save(f)
}

// RemoveRepo forgets a repository and its cached index.
func (s *Store) RemoveRepo(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	if !repoName.MatchString(name) || !f.Remove(name) {
		return apierr.New(apierr.NotFound, "repository %q not found", name)
	}
	if err := s.save(f); err != nil {
		return err
	}
	for _, cached := range []string{helmpath.CacheIndexFile(name), helmpath.CacheChartsFile(name)} {
		if err := os.Remove(filepath.Join(s.repoCache(), cached)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return apierr.New(apierr.Internal, "remove cached index: %v", err)
		}
	}
	return nil
}

// UpdateRepos downloads the index of the named repositories, or of all. A
// failure does not stop the others.
func (s *Store) UpdateRepos(names []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	entries := f.Repositories
	if len(names) > 0 {
		entries = nil
		for _, n := range names {
			e := f.Get(n)
			if e == nil {
				return apierr.New(apierr.NotFound, "repository %q not found", n)
			}
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	if err := s.ensureDirs(); err != nil {
		return err
	}
	errs := make([]error, len(entries))
	var wg sync.WaitGroup
	for i, e := range entries {
		wg.Go(func() { errs[i] = s.download(e) })
	}
	wg.Wait()
	var failed []string
	code := apierr.Invalid
	for _, err := range errs {
		if err != nil {
			ae := apierr.As(err)
			code, failed = ae.Code, append(failed, ae.Message)
		}
	}
	if len(failed) > 0 {
		return apierr.New(code, "%s", strings.Join(failed, "; "))
	}
	return nil
}

// errNotDownloaded is index's error for a repository without a cached index.
var errNotDownloaded = errors.New("index not downloaded")

// index is a repository's cached index.
func (s *Store) index(name string) (*repo.IndexFile, error) {
	idx, err := repo.LoadIndexFile(filepath.Join(s.repoCache(), helmpath.CacheIndexFile(name)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNotDownloaded
	}
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "the cached index of %s is damaged; update the repository", name)
	}
	return idx, nil
}

// Search returns the latest version of every cached chart whose name,
// description or keywords contain query. It never contacts a repository.
func (s *Store) Search(query string) ([]ChartVersion, error) {
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	out := []ChartVersion{}
	for _, e := range f.Repositories {
		idx, err := s.index(e.Name)
		if errors.Is(err, errNotDownloaded) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for name, versions := range idx.Entries {
			if len(versions) == 0 {
				continue
			}
			latest, err := idx.Get(name, "")
			if err != nil {
				latest = versions[0] // only pre-releases
			}
			text := e.Name + "/" + name + " " + latest.Description + " " + strings.Join(latest.Keywords, " ")
			if !strings.Contains(strings.ToLower(text), q) {
				continue
			}
			out = append(out, ChartVersion{
				Repo: e.Name, Name: name, Version: latest.Version,
				AppVersion: latest.AppVersion, Description: latest.Description,
			})
		}
	}
	slices.SortFunc(out, func(a, b ChartVersion) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Repo, b.Repo))
	})
	return out[:min(len(out), maxSearchResults)], nil
}

// SafeRef is a chart reference without any credentials in it, for the audit
// log and messages.
func SafeRef(ref string) string {
	if u, err := url.Parse(ref); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	} else if err != nil {
		return "unreadable"
	}
	return ref
}

// checkRef accepts "repo/name" of an added repository and "oci://" refs;
// local paths and plain URLs are refused.
func (s *Store) checkRef(ref string) error {
	if registry.IsOCI(ref) {
		if u, err := url.Parse(ref); err != nil || u.Host == "" || u.User != nil {
			return apierr.New(apierr.Invalid, "invalid OCI reference; log in with `helm registry login`, not in the URL")
		}
		return nil
	}
	name, chartName, ok := strings.Cut(ref, "/")
	if !ok || chartName == "" || strings.Contains(chartName, "/") {
		return apierr.New(apierr.Invalid, "a chart is repo/name or oci://registry/path")
	}
	f, err := s.load()
	if err != nil {
		return err
	}
	if !f.Has(name) {
		return apierr.New(apierr.NotFound, "repository %q not found", name)
	}
	return nil
}

func registryClient() (*registry.Client, error) {
	rc, err := registry.NewClient(registry.ClientOptEnableCache(true), registry.ClientOptWriter(io.Discard))
	if err != nil {
		return nil, apierr.New(apierr.Internal, "read registry credentials: %v", err)
	}
	return rc, nil
}

// Archive is one chart archive as fetched. Loading it again gives the same
// chart, whatever the repository serves meanwhile.
type Archive struct {
	ref  string
	data []byte
	// Digest is "sha256:<hex>" of the archive.
	Digest string
	// Version is what to request to fetch this chart again: the chart version,
	// or an OCI chart's tag.
	Version string
}

// ociTag is the tag of a resolved OCI reference; "" for one by digest.
func ociTag(u *url.URL) string {
	last := u.Path[strings.LastIndex(u.Path, "/")+1:]
	if strings.Contains(last, "@") {
		return ""
	}
	_, tag, _ := strings.Cut(last, ":")
	return tag
}

// Fetch returns the archive of the chart ref names, downloading it unless
// cached.
func (s *Store) Fetch(ref ChartRef) (*Archive, error) {
	if err := s.checkRef(ref.Chart); err != nil {
		return nil, err
	}
	if err := s.ensureDirs(); err != nil {
		return nil, err
	}
	dl := downloader.ChartDownloader{
		Out:              io.Discard,
		Verify:           downloader.VerifyNever,
		Getters:          getter.Getters(),
		RepositoryConfig: s.file(),
		RepositoryCache:  s.repoCache(),
		ContentCache:     s.content(),
	}
	if registry.IsOCI(ref.Chart) {
		rc, err := registryClient()
		if err != nil {
			return nil, err
		}
		dl.RegistryClient = rc
		dl.Options = []getter.Option{getter.WithRegistryClient(rc)}
	}
	fetchError := func(err error) error {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return apierr.New(apierr.Unreachable, "%sfetch chart %s: %v", UnreachableMessage, ref.Chart, err)
		}
		return apierr.New(apierr.Invalid, "fetch chart %s: %v", ref.Chart, err)
	}
	version, tag := ref.Version, ""
	if registry.IsOCI(ref.Chart) {
		// Resolved once, so that the tag is known even when it is not the
		// chart's version ("v1.2.3" holding 1.2.3).
		_, u, err := dl.ResolveChartVersion(ref.Chart, ref.Version)
		if err != nil {
			return nil, fetchError(err)
		}
		if tag = ociTag(u); tag != "" {
			version = tag
		}
	}
	path, _, err := dl.DownloadToCache(ref.Chart, version)
	if err != nil {
		return nil, fetchError(err)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the downloader's cache under the Store
	if err != nil {
		return nil, apierr.New(apierr.Internal, "read chart %s: %v", ref.Chart, err)
	}
	a := &Archive{ref: ref.Chart, data: data, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(data)), Version: tag}
	if !registry.IsOCI(ref.Chart) {
		c, err := a.Load()
		if err != nil {
			return nil, err
		}
		a.Version = c.Metadata.Version
	}
	return a, nil
}

// Load returns a fresh copy of the chart: Helm changes the charts it renders.
func (a *Archive) Load() (*chart.Chart, error) {
	c, err := loader.LoadArchive(bytes.NewReader(a.data))
	if err != nil {
		return nil, apierr.New(apierr.Invalid, "load chart %s: %v", a.ref, err)
	}
	if t := c.Metadata.Type; t != "" && t != "application" {
		return nil, apierr.New(apierr.Invalid, "%s charts cannot be installed", t)
	}
	deps := make([]ci.Dependency, len(c.Metadata.Dependencies))
	for i, d := range c.Metadata.Dependencies {
		deps[i] = d
	}
	if err := action.CheckDependencies(c, deps); err != nil {
		return nil, apierr.New(apierr.Invalid, "chart %s: %v", a.ref, err)
	}
	return c, nil
}

// ChartInfo downloads a chart and describes it.
func (s *Store) ChartInfo(ref ChartRef) (ChartInfo, error) {
	archive, err := s.Fetch(ref)
	if err != nil {
		return ChartInfo{}, err
	}
	c, err := archive.Load()
	if err != nil {
		return ChartInfo{}, err
	}
	info := ChartInfo{
		Name: c.Metadata.Name, Version: archive.Version, AppVersion: c.Metadata.AppVersion,
		Description: c.Metadata.Description, Versions: []string{},
	}
	for _, f := range c.Files {
		if strings.EqualFold(f.Name, "README.md") {
			info.Readme = string(f.Data)
		}
	}
	for _, f := range c.Raw {
		if f.Name == "values.yaml" {
			info.Values = string(f.Data)
		}
	}
	if registry.IsOCI(ref.Chart) {
		rc, err := registryClient()
		if err != nil {
			return ChartInfo{}, err
		}
		// A registry may not allow listing tags: the chart is still shown.
		tagged := strings.TrimPrefix(ref.Chart, registry.OCIScheme+"://")
		if i := strings.LastIndex(tagged, ":"); i > strings.LastIndex(tagged, "/") {
			tagged = tagged[:i]
		}
		if tags, err := rc.Tags(tagged); err == nil {
			info.Versions = tags
		}
		return info, nil
	}
	name, chartName, _ := strings.Cut(ref.Chart, "/")
	idx, err := s.index(name)
	if errors.Is(err, errNotDownloaded) {
		return info, nil
	}
	if err != nil {
		return ChartInfo{}, err
	}
	for _, v := range idx.Entries[chartName] {
		info.Versions = append(info.Versions, v.Version)
	}
	return info, nil
}
