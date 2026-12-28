package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/apierr"
)

const page = "https://github.com/o/r/releases/tag/v1.2.3"

// serve points apiBase at a test server running h.
func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	orig := apiBase
	apiBase = srv.URL
	t.Cleanup(func() {
		apiBase = orig
		srv.Close()
	})
	return srv
}

func release(tag, htmlURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"tag_name":"`+tag+`","html_url":"`+htmlURL+`","published_at":"2026-01-02T03:04:05Z"}`)
	}
}

func TestCheckCompare(t *testing.T) {
	tests := []struct {
		name, current, tag string
		newer              bool
	}{
		{"newer", "1.2.2", "v1.2.3", true},
		{"numeric not lexical", "1.9.0", "v1.10.0", true},
		{"same", "1.2.3", "v1.2.3", false},
		{"older", "1.3.0", "v1.2.3", false},
		{"release after its rc", "1.2.3-rc.1", "v1.2.3", true},
		{"rc of an older release", "1.3.0-rc.1", "v1.2.3", false},
		{"rc ordering", "1.2.3-rc.2", "v1.2.3-rc.10", true},
		{"rc before release", "1.2.3", "v1.2.3-rc.1", false},
		{"build metadata ignored", "1.2.3+abc", "v1.2.3", false},
		{"dev", "dev", "v9.0.0", false},
		{"dev build version", "0.0.0-dev", "v9.0.0", false},
		{"unparseable tag", "1.0.0", "nightly", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serve(t, release(tt.tag, page))
			got, err := Check(context.Background(), nil, "o/r", tt.current)
			require.NoError(t, err)
			assert.Equal(t, tt.newer, got.Newer)
			assert.Equal(t, tt.current, got.Current)
		})
	}
}

func TestCheckRequestAndResult(t *testing.T) {
	var req *http.Request
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		req = r.Clone(context.Background())
		release("v1.2.3", page)(w, r)
	})
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "x"}})
	client := &http.Client{Jar: jar}

	got, err := Check(context.Background(), client, "o/r", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, Info{Current: "1.0.0", Latest: "1.2.3", Newer: true, URL: page, PublishedAt: "2026-01-02T03:04:05Z"}, got)
	assert.Equal(t, http.MethodGet, req.Method)
	assert.Equal(t, "/repos/o/r/releases/latest", req.URL.Path)
	assert.Equal(t, "application/vnd.github+json", req.Header.Get("Accept"))
	assert.Equal(t, "Spar/1.0.0", req.Header.Get("User-Agent"))
	assert.Empty(t, req.Header.Get("Authorization"))
	assert.Empty(t, req.Header.Get("Cookie"))
}

func TestCheckRejectsNonGitHubURL(t *testing.T) {
	for _, bad := range []string{"http://github.com/o/r", "https://github.com.evil.test/o/r", "https://evil.test/", "javascript:alert(1)"} {
		serve(t, release("v2.0.0", bad))
		got, err := Check(context.Background(), nil, "o/r", "1.0.0")
		require.NoError(t, err)
		assert.Empty(t, got.URL, bad)
		assert.True(t, got.Newer)
	}
}

func TestCheckNotFoundIsNoUpdate(t *testing.T) {
	serve(t, http.NotFound)
	got, err := Check(context.Background(), nil, "o/r", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, Info{Current: "1.0.0"}, got)
}

func TestCheckFailuresAreUnreachable(t *testing.T) {
	tests := []struct {
		name, message string
		handler       http.HandlerFunc
	}{
		{"rate limit", "GitHub rate limit reached; try again later", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.WriteHeader(http.StatusForbidden)
		}},
		{"server error", "GitHub returned HTTP 500", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}},
		{"malformed JSON", "GitHub sent an invalid response", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"tag_name":`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serve(t, tt.handler)
			_, err := Check(context.Background(), nil, "o/r", "1.0.0")
			var ae *apierr.Error
			require.True(t, errors.As(err, &ae), "%v", err)
			assert.Equal(t, apierr.Unreachable, ae.Code)
			assert.Equal(t, tt.message, ae.Message)
		})
	}
}

func TestCheckTransportFailureIsUnreachable(t *testing.T) {
	serve(t, http.NotFound).Close()
	_, err := Check(context.Background(), nil, "o/r", "1.0.0")
	var ae *apierr.Error
	require.True(t, errors.As(err, &ae), "%v", err)
	assert.Equal(t, apierr.Unreachable, ae.Code)
}
