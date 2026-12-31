package applog

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const masked = "[REDACTED]"

var (
	// secretKeys are matched against keys lower-cased with '-' and '_'
	// removed.
	secretKeys = []string{"token", "password", "secret", "authorization", "bearer", "clientkey", "clientcertificatedata"}

	keySeparators = strings.NewReplacer("-", "", "_", "")

	// secretValue finds bearer credentials and JWTs anywhere in a string.
	secretValue = regexp.MustCompile(`Bearer [A-Za-z0-9._~+/=-]+|eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`)
)

func secretKey(key string) bool {
	k := keySeparators.Replace(strings.ToLower(key))
	return slices.ContainsFunc(secretKeys, func(s string) bool { return strings.Contains(k, s) })
}

// scrub masks the secret-looking parts of s.
func scrub(s string) string {
	if !strings.Contains(s, "Bearer ") && !strings.Contains(s, "eyJ") {
		return s
	}
	return secretValue.ReplaceAllString(s, masked)
}

// SafeRef is a URL or chart reference without what may hold credentials:
// userinfo, query and fragment. It is for the audit log and messages.
func SafeRef(ref string) string {
	u, err := url.Parse(ref)
	// Opaque is "user:password@host" written without "//"; a scheme with no
	// host ("https:/user:password@host") leaves the same in the path.
	if err != nil || u.Opaque != "" || u.Scheme != "" && u.Scheme != "file" && u.Host == "" {
		return "unreadable"
	}
	if u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
		return ref
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

// urlKey reports the attributes under which the Helm SDK logs repository and
// chart URLs.
func urlKey(key string) bool { return key == "url" || key == "source" }

// redact is the ReplaceAttr of the log: defence in depth, so that a secret
// passed to a log call by mistake does not reach the disk. It is not a licence
// to log credentials.
func redact(groups []string, a slog.Attr) slog.Attr {
	if secretKey(a.Key) || slices.ContainsFunc(groups, secretKey) {
		return slog.String(a.Key, masked)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		s := a.Value.String()
		if urlKey(a.Key) && strings.Contains(s, "://") {
			s = SafeRef(s)
		}
		a.Value = slog.StringValue(scrub(s))
	case slog.KindAny:
		switch v := a.Value.Any().(type) {
		case slog.Level, *slog.Source:
		case error:
			a.Value = slog.StringValue(scrub(v.Error()))
		default:
			a.Value = slog.AnyValue(redactAny(v))
		}
	}
	return a
}

// redactAny applies the same rules inside maps, structs and slices, as they
// would be encoded.
func redactAny(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return scrub(fmt.Sprintf("%+v", v))
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		return scrub(string(b))
	}
	return redactTree(tree)
}

func redactTree(v any) any {
	switch v := v.(type) {
	case string:
		return scrub(v)
	case []any:
		for i := range v {
			v[i] = redactTree(v[i])
		}
	case map[string]any:
		for k := range v {
			if secretKey(k) {
				v[k] = masked
			} else {
				v[k] = redactTree(v[k])
			}
		}
	}
	return v
}
