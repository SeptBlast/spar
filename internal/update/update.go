// Package update asks GitHub whether a newer Spar release exists. It is only
// run when the user (or their opt-in preference) asks, and sends nothing but
// the request itself and the running version in the User-Agent.
package update

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SeptBlast/spar/internal/apierr"
)

// apiBase is the GitHub API origin; tests replace it.
var apiBase = "https://api.github.com"

const (
	timeout = 10 * time.Second
	// maxBody bounds the release document, whose notes can be long.
	maxBody = 1 << 20
)

// Info is the result of an update check.
type Info struct {
	// Current is the running version, as given.
	Current string `json:"current"`
	// Latest is the latest release's version without a leading "v", empty
	// when there is no published release.
	Latest string `json:"latest"`
	Newer  bool   `json:"newer"`
	// URL is the release page on github.com, or empty.
	URL         string `json:"url"`
	PublishedAt string `json:"publishedAt"`
}

// Check fetches the latest release of repo (owner/name) and compares it with
// current. A missing release (or private repository) is not an error. A nil
// client means http.DefaultClient; its cookie jar is never used.
func Check(ctx context.Context, client *http.Client, repo, current string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return Info{}, apierr.New(apierr.Internal, "update check: %v", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Spar/"+current)

	if client == nil {
		client = http.DefaultClient
	}
	noCookies := *client
	noCookies.Jar = nil
	resp, err := noCookies.Do(req)
	if err != nil {
		return Info{}, apierr.New(apierr.Unreachable, "could not reach GitHub")
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return Info{Current: current}, nil
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return Info{}, apierr.New(apierr.Unreachable, "GitHub rate limit reached; try again later")
	case resp.StatusCode != http.StatusOK:
		return Info{}, apierr.New(apierr.Unreachable, "GitHub returned HTTP %d", resp.StatusCode)
	}

	var release struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&release); err != nil {
		return Info{}, apierr.New(apierr.Unreachable, "GitHub sent an invalid response")
	}
	info := Info{
		Current:     current,
		Latest:      strings.TrimPrefix(release.TagName, "v"),
		PublishedAt: release.PublishedAt,
	}
	if strings.HasPrefix(release.HTMLURL, "https://github.com/") {
		info.URL = release.HTMLURL
	}
	info.Newer = newer(info.Latest, current)
	return info, nil
}

// version is a parsed semantic version; pre is empty for a release.
type version struct {
	core [3]uint64
	pre  string
}

func parse(s string) (version, bool) {
	s, _, _ = strings.Cut(strings.TrimPrefix(s, "v"), "+")
	s, pre, _ := strings.Cut(s, "-")
	v := version{pre: pre}
	parts := strings.Split(s, ".")
	if len(parts) != len(v.core) {
		return version{}, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return version{}, false
		}
		v.core[i] = n
	}
	return v, true
}

// newer reports whether latest is a later version than current. Development
// builds and unparseable versions are never out of date.
func newer(latest, current string) bool {
	if current == "0.0.0-dev" {
		return false
	}
	l, lok := parse(latest)
	c, cok := parse(current)
	if !lok || !cok {
		return false
	}
	for i := range l.core {
		if l.core[i] != c.core[i] {
			return l.core[i] > c.core[i]
		}
	}
	switch {
	case l.pre == c.pre || c.pre == "":
		return false
	case l.pre == "":
		return true
	}
	return comparePre(l.pre, c.pre) > 0
}

// comparePre orders two non-empty pre-release strings as semver 2.0 does:
// dot-separated identifiers, numeric ones by value and before alphanumeric
// ones, a shorter list first.
func comparePre(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(as), len(bs)) {
		an, aerr := strconv.ParseUint(as[i], 10, 64)
		bn, berr := strconv.ParseUint(bs[i], 10, 64)
		var c int
		switch {
		case aerr == nil && berr == nil:
			c = cmp.Compare(an, bn)
		case aerr == nil:
			c = -1
		case berr == nil:
			c = 1
		default:
			c = strings.Compare(as[i], bs[i])
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(as), len(bs))
}
