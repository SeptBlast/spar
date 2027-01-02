package ai

import (
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/SeptBlast/spar/internal/resources"
)

const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// maxNesting bounds documents held in strings of documents held in strings.
const maxNesting = 4

var (
	// credentialWords mark a name, lower-cased and without separators, whose
	// value is a credential.
	credentialWords = []string{
		"password", "passwd", "passphrase", "passcode", "pwd", "secret", "token", "apikey", "privatekey", "accesskey",
		"accountkey", "credential", "authorization", "cookie", "clientkeydata", "amzsignature", "requirepass",
		"masterauth", "encryptionkey", "signingkey", "masterkey", "jwtkey", "sshkey", "appkey", "tlskey",
		"dockerconfigjson",
	}
	// notSecret ends the names that point at a secret rather than hold one,
	// and the counters of model tokens.
	notSecret = []string{
		"name", "names", "namespace", "class", "ref", "refs", "file", "path", "dir", "mode", "seconds", "ttl", "expiry",
		"expiration", "type", "numtokens", "parallelism",
		// A class of error, as in "TokenExpiredException: …".
		"exception", "error",
		"maxtokens", "maxnewtokens", "maxinputtokens", "maxoutputtokens", "maxcompletiontokens", "prompttokens",
		"completiontokens", "inputtokens", "outputtokens", "totaltokens", "tokencount", "tokenlimit", "tokensused",
		// Batching limits of GPU inference servers: vLLM's max_num_batched_tokens,
		// TEI's max_batch_tokens, SGLang's max_prefill_tokens, TGI's
		// max_batch_prefill_tokens and max_waiting_tokens.
		"batchtokens", "batchedtokens", "prefilltokens", "waitingtokens",
	}
	nameSeparator = strings.NewReplacer("-", "", "_", "", ".", "", "[", "", "]", "")
	documentBreak = regexp.MustCompile(`(?m)^---[^\n]*$`)
	// mayHoldSecret is what makes a string worth parsing.
	mayHoldSecret = regexp.MustCompile(`(?i)kind|pass|pwd|secret|token|key|auth|credential|cookie|stringData|-a\b|-p`)
)

// goType is a Kubernetes type in an error, as in "*v1.Secret: …".
var goType = regexp.MustCompile(`^v\d+(?:(?:alpha|beta)\d+)?\.[A-Z]`)

// longValue reports the names whose value may be several words.
func longValue(name string) bool {
	n := nameSeparator.Replace(strings.ToLower(name))
	return slices.ContainsFunc([]string{"pass", "pwd", "authorization", "cookie"}, func(s string) bool { return strings.Contains(n, s) }) ||
		n == "stringdata" || n == "data"
}

// secretName reports whether the value under this name is a credential.
func secretName(name string) bool {
	n := nameSeparator.Replace(strings.ToLower(name))
	if goType.MatchString(name) || slices.ContainsFunc(notSecret, func(s string) bool { return strings.HasSuffix(n, s) }) {
		return false
	}
	if slices.ContainsFunc(credentialWords, func(s string) bool { return strings.Contains(n, s) }) {
		return true
	}
	// Words too short to look for anywhere: a URL's "sig", "_auth", "DB_PASS"
	// and "dbPass".
	return n == "sig" || strings.HasSuffix(strings.ToLower(name), "_auth") ||
		slices.ContainsFunc(words(name), func(w string) bool { return strings.EqualFold(w, "pass") })
}

// words splits DB_PASS, db.pass and dbPass alike.
func words(name string) []string {
	var out []string
	start, previous := 0, rune(0)
	for i, r := range name {
		switch {
		case r == '_' || r == '-' || r == '.':
			out, start = append(out, name[start:i]), i+1
		case unicode.IsUpper(r) && unicode.IsLower(previous):
			out, start = append(out, name[start:i]), i
		}
		previous = r
	}
	return append(out, name[start:])
}

// referenceField reports a field that says where a secret is, not what it is.
func referenceField(k string) bool {
	switch k {
	case "name", "key", "namespace", "optional", "path", "mode", "defaultMode":
		return true
	}
	return slices.ContainsFunc([]string{"Ref", "Refs", "Name", "Seconds"}, func(s string) bool { return strings.HasSuffix(k, s) })
}

// maskTree masks every string and number in v, in place where v is a map or a
// list. Reference fields are kept unless all is set.
func maskTree(v any, all bool) any {
	switch v := v.(type) {
	case string:
		if v == "" {
			return v
		}
		return redacted
	case int64, float64:
		return redacted
	case map[string]any:
		for k, child := range v {
			if all || !referenceField(k) {
				v[k] = maskTree(child, all)
			}
		}
	case []any:
		for i := range v {
			v[i] = maskTree(v[i], all)
		}
	}
	return v
}

// holdsSecret reports whether masking the YAML or JSON in s would change it.
// What does not parse is taken to hold one.
func holdsSecret(s string, all bool) bool {
	// An unquoted "[REDACTED]" would read as a list.
	s = strings.ReplaceAll(s, redacted, `""`)
	var before, after any
	if yaml.Unmarshal([]byte(s), &before) != nil || yaml.Unmarshal([]byte(s), &after) != nil {
		return true
	}
	return !reflect.DeepEqual(before, maskTree(after, all))
}

// SanitizeObject returns a copy of obj without managedFields, the kubectl
// last-applied annotation, Secret values (the keys are kept) and the values of
// fields named like a credential, including those of manifests held in its
// strings. It does not run Redact: do that on whatever is made of the result.
func SanitizeObject(obj *unstructured.Unstructured) *unstructured.Unstructured {
	if obj == nil {
		return nil
	}
	out := obj.DeepCopy()
	unstructured.RemoveNestedField(out.Object, "metadata", "managedFields")
	if gvk := out.GroupVersionKind(); gvk.Group == "aquasecurity.github.io" && strings.HasSuffix(gvk.Kind, "ExposedSecretReport") {
		resources.MaskExposedSecrets(resources.GVR{Group: gvk.Group, Resource: "exposedsecretreports"}, out.Object)
	}
	sanitize(out.Object, 0)
	return out
}

// sanitize returns v sanitised, changing maps and lists in place.
func sanitize(v any, depth int) any {
	switch v := v.(type) {
	case string:
		return sanitizeString(v, depth)
	case []any:
		maskArgs(v, commandLine(v))
		for i := range v {
			v[i] = sanitize(v[i], depth)
		}
	case map[string]any:
		sanitizeMap(v, depth)
	}
	return v
}

func sanitizeMap(v map[string]any, depth int) {
	delete(v, lastAppliedAnnotation)
	metadata, _ := v["metadata"].(map[string]any)
	switch v["kind"] {
	case "Secret":
		if v["apiVersion"] == "v1" || v["apiVersion"] == nil {
			maskSecretObject(v)
		}
	case "SecretList":
		items, _ := v["items"].([]any)
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				maskSecretObject(m)
			}
		}
	case "ConfigMap":
		// Helm's ConfigMap driver stores the release, values included.
		if labels, _ := metadata["labels"].(map[string]any); labels["owner"] == "helm" {
			for _, field := range []string{"data", "binaryData"} {
				if m, ok := v[field].(map[string]any); ok && m["release"] != nil {
					m["release"] = redacted
				}
			}
		}
	}
	// {name: DB_PASSWORD, value: …}, as in a container's env.
	name, _ := v["name"].(string)
	key, _ := v["key"].(string)
	if value, ok := v["value"]; ok && (secretName(name) || secretName(key)) {
		v["value"] = maskTree(value, false)
	}
	// A container's command and args are one command line.
	command, _ := v["command"].([]any)
	args, _ := v["args"].([]any)
	argv := slices.Concat(command, args)
	maskArgs(argv, commandLine(argv))
	copy(command, argv)
	copy(args, argv[len(command):])
	for k, child := range v {
		switch {
		case k == "stringData":
			v[k] = maskTree(child, true)
		case secretName(k):
			v[k] = maskTree(child, false)
		}
		// What is left, reference fields included, is looked into.
		v[k] = sanitize(v[k], depth)
	}
}

func maskSecretObject(v map[string]any) {
	metadata, _ := v["metadata"].(map[string]any)
	for _, field := range []any{v["data"], v["stringData"], metadata["annotations"], metadata["labels"]} {
		m, _ := field.(map[string]any)
		for k := range m {
			m[k] = redacted
		}
	}
}

func commandLine(list []any) string {
	var s []string
	for _, item := range list {
		if arg, ok := item.(string); ok {
			s = append(s, arg)
		}
	}
	return strings.Join(s, " ")
}

// maskArgs masks, in an argument list, what follows a credential's flag.
// line is the whole command, which says what the short flags mean.
func maskArgs(list []any, line string) {
	redis := strings.Contains(line, "redis-")
	mysql := strings.Contains(line, "mysql") || strings.Contains(line, "mariadb")
	sshpass := strings.Contains(line, "sshpass")
	curl := strings.Contains(line, "curl")
	for i, item := range list {
		flag, _ := item.(string)
		if !strings.HasPrefix(flag, "-") {
			continue
		}
		if mysql && len(flag) > 2 && strings.HasPrefix(flag, "-p") {
			list[i] = "-p" + redacted
			continue
		}
		if i+1 >= len(list) {
			continue
		}
		next, ok := list[i+1].(string)
		if !ok || strings.HasPrefix(next, "-") {
			continue
		}
		switch {
		case !strings.Contains(flag, "=") && secretName(flag), redis && flag == "-a", sshpass && flag == "-p":
			list[i+1] = redacted
		case curl && (flag == "-u" || flag == "--user"):
			if user, _, found := strings.Cut(next, ":"); found {
				list[i+1] = user + ":" + redacted
			}
		}
	}
}

// sanitizeString sanitises a manifest or configuration held in a string. A
// string that is not changed is returned as it was.
func sanitizeString(s string, depth int) string {
	text := strings.TrimSpace(s)
	isJSON := strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")
	if !isJSON && (!strings.Contains(text, "\n") || !strings.Contains(text, ":")) {
		return s
	}
	if !mayHoldSecret.MatchString(text) {
		return s
	}
	var docs []any
	parsed := depth < maxNesting
	if parsed {
		for _, part := range documentBreak.Split(text, -1) {
			var doc any
			if yaml.Unmarshal([]byte(part), &doc) != nil {
				parsed = false
				break
			}
			switch doc.(type) {
			case map[string]any, []any:
				docs = append(docs, doc)
			case nil:
			default:
				parsed = false
			}
		}
	}
	if !parsed {
		if secretManifest.MatchString(text) {
			return redacted
		}
		return s
	}
	changed := false
	out := make([]string, len(docs))
	for i, doc := range docs {
		before := runtimeCopy(doc)
		doc = sanitize(doc, depth+1)
		changed = changed || !reflect.DeepEqual(before, doc)
		var b []byte
		var err error
		if isJSON {
			b, err = json.Marshal(doc)
		} else {
			b, err = yaml.Marshal(doc)
		}
		if err != nil {
			return redacted
		}
		out[i] = string(b)
	}
	switch {
	case !changed:
		return s
	case isJSON:
		return strings.Join(out, "\n")
	}
	return strings.Join(out, "---\n")
}

// runtimeCopy copies what yaml.Unmarshal produces.
func runtimeCopy(v any) any {
	switch v := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, child := range v {
			m[k] = runtimeCopy(child)
		}
		return m
	case []any:
		l := make([]any, len(v))
		for i, child := range v {
			l[i] = runtimeCopy(child)
		}
		return l
	}
	return v
}
