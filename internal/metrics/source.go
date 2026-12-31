package metrics

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/config"
)

// The modes and authentications of a config.MetricsSource.
const (
	ModeAuto    = "auto"
	ModeService = "service"
	ModeURL     = "url"
	ModeOff     = "off"

	AuthNone   = "none"
	AuthBasic  = "basic"
	AuthBearer = "bearer"
)

// Validate refuses a source Spar will not use. It reads no file and contacts
// nothing.
func Validate(src config.MetricsSource) error {
	invalid := func(format string, args ...any) error { return apierr.New(apierr.Invalid, format, args...) }
	// Printable ASCII: a tenant is sent as a header.
	if strings.ContainsFunc(src.Tenant, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return invalid("the tenant must not contain spaces or control characters")
	}
	if !slices.Contains([]string{"", AuthNone, AuthBasic, AuthBearer}, src.Auth) {
		return invalid("authentication must be none, basic or bearer")
	}
	if src.Mode != ModeURL && src.Auth != "" && src.Auth != AuthNone {
		return invalid("basic and bearer authentication need a direct URL")
	}
	switch src.Mode {
	case "", ModeAuto, ModeOff:
		return nil
	case ModeService:
		return validateService(src)
	case ModeURL:
		return validateURL(src)
	}
	return invalid("the metrics mode must be auto, service, url or off")
}

func validateService(src config.MetricsSource) error {
	invalid := func(format string, args ...any) error { return apierr.New(apierr.Invalid, format, args...) }
	if len(validation.IsDNS1123Label(src.Namespace)) > 0 || len(validation.IsDNS1123Label(src.Service)) > 0 {
		return invalid("a namespace and a Service name are required")
	}
	number, err := strconv.Atoi(src.Port)
	if err == nil && len(validation.IsValidPortNum(number)) > 0 || err != nil && len(validation.IsDNS1123Label(src.Port)) > 0 {
		return invalid("the port must be a port name or number")
	}
	if src.Scheme != "" && src.Scheme != "http" && src.Scheme != "https" {
		return invalid("the scheme must be http or https")
	}
	if strings.ContainsAny(src.PathPrefix, "?#%\\") || slices.ContainsFunc(strings.Split(src.PathPrefix, "/"),
		func(s string) bool { return s == "." || s == ".." }) {
		return invalid("the path prefix must be a plain path")
	}
	return nil
}

// validateURL allows https, and http only to this machine (a port-forward).
func validateURL(src config.MetricsSource) error {
	invalid := func(format string, args ...any) error { return apierr.New(apierr.Invalid, format, args...) }
	u, err := url.Parse(src.URL)
	switch {
	case err != nil || u.Host == "":
		return invalid("not a Prometheus URL")
	// net/http IDNA-maps a Unicode host, so two that look alike here may not be
	// the same server: punycode is unambiguous.
	case strings.ContainsFunc(u.Host, func(r rune) bool { return r >= utf8.RuneSelf }):
		return invalid("write a non-ASCII host name in punycode (xn--…)")
	case u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost"):
		return invalid("the URL must use https; http is allowed only for 127.0.0.1 and localhost")
	case u.User != nil:
		return invalid("put no user name or password in the URL")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return invalid("the URL must have no query or fragment")
	}
	if src.Auth == AuthBasic && (src.Username == "" || strings.Contains(src.Username, ":")) {
		return invalid("basic authentication needs a user name without a colon")
	}
	if src.CAFile != "" {
		if _, _, err := caPath(src.CAFile); err != nil {
			return err
		}
	}
	return nil
}

// Origin is the scheme and host of a direct URL, which its secret is for. A
// default port is left out, as a browser's origin leaves it out.
func Origin(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	host := u.Host
	if p := u.Port(); p == "443" && u.Scheme == "https" || p == "80" && u.Scheme == "http" {
		host = strings.TrimSuffix(host, ":"+p)
	}
	// Only ASCII is folded: Unicode folding maps distinct hosts together.
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, u.Scheme+"://"+host)
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// caPath expands the ~/ of a CA file and requires it to be in the home
// directory, which it also returns.
func caPath(path string) (file, home string, err error) {
	home, err = os.UserHomeDir()
	if err != nil {
		return "", "", apierr.New(apierr.Internal, "resolve home directory: %v", err)
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) || !within(home, filepath.Clean(path)) {
		return "", "", apierr.New(apierr.Invalid, "the CA file must be under your home directory")
	}
	return filepath.Clean(path), home, nil
}

// resolveCAFile is caPath with symlinks followed, so none leads outside.
func resolveCAFile(path string) (string, error) {
	file, home, err := caPath(path)
	if err != nil {
		return "", err
	}
	if file, err = filepath.EvalSymlinks(file); err == nil {
		home, err = filepath.EvalSymlinks(home)
	}
	if err != nil {
		return "", apierr.New(apierr.Invalid, "read the CA file: %v", err)
	}
	if !within(home, file) {
		return "", apierr.New(apierr.Invalid, "the CA file must be under your home directory")
	}
	return file, nil
}
