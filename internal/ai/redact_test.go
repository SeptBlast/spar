package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestRedact_Golden(t *testing.T) {
	extra := []*regexp.Regexp{regexp.MustCompile(`ACME-\d{6}`)}
	files, err := filepath.Glob("testdata/redact/*.in")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			in, err := os.ReadFile(file)
			require.NoError(t, err)
			want, err := os.ReadFile(strings.TrimSuffix(file, ".in") + ".golden")
			require.NoError(t, err)
			got := Redact(string(in), extra)
			// Every credential of a leak_ fixture is spelt zzLEAK…
			assert.NotContains(t, strings.ToLower(got), "zzleak")
			if *update {
				require.NoError(t, os.WriteFile(strings.TrimSuffix(file, ".in")+".golden", []byte(got), 0o600))
				want = []byte(got)
			}
			assert.Equal(t, string(want), got)
			assert.Equal(t, got, Redact(got, extra), "not idempotent")
		})
	}
}

func object(m map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: m}
}

func TestSanitizeObject_Secret(t *testing.T) {
	in := object(map[string]any{
		"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{
			"name":          "db",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
			"annotations": map[string]any{
				lastAppliedAnnotation: `{"data":{"a":"plainvalue1"}}`,
				"note":                "plainvalue2",
			},
		},
		"data":       map[string]any{"a": "plainvalue3"},
		"stringData": map[string]any{"b": "plainvalue4"},
	})
	before := in.DeepCopy()

	got := SanitizeObject(in)

	assert.Equal(t, map[string]any{"a": redacted}, got.Object["data"])
	assert.Equal(t, map[string]any{"b": redacted}, got.Object["stringData"])
	assert.Equal(t, map[string]any{"name": "db", "annotations": map[string]any{"note": redacted}}, got.Object["metadata"])
	assert.Equal(t, before, in, "the input was changed")
	assert.Nil(t, SanitizeObject(nil))
}

func TestSanitizeObject_SecretNamedFields(t *testing.T) {
	ref := map[string]any{"secretKeyRef": map[string]any{"name": "db-secret", "key": "password"}}
	got := SanitizeObject(object(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"spec": map[string]any{
			"containers": []any{map[string]any{
				"env": []any{
					map[string]any{"name": "DB_PASSWORD", "value": "hunter2"},
					map[string]any{"name": "API_TOKEN", "valueFrom": ref},
					map[string]any{"name": "SECRET_NAME", "value": "web-tls"},
				},
				"args": []any{"--password", "hunter2", "--token-file", "/t", "--verbose"},
			}},
			"automountServiceAccountToken": true,
		},
		"data":     map[string]any{"password": "hunter2", "pin.token": int64(1234), "apiKeys": []any{"k1", "k2"}},
		"settings": []any{map[string]any{"key": "client_secret", "value": "hunter2"}},
		"template": map[string]any{"apiVersion": "v1", "kind": "Secret", "data": map[string]any{"x": "aHVudGVyMg=="}},
		"report":   map[string]any{},
	}))

	c := got.Object["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)
	env := c["env"].([]any)
	assert.Equal(t, redacted, env[0].(map[string]any)["value"])
	assert.Equal(t, ref, env[1].(map[string]any)["valueFrom"])
	assert.Equal(t, "web-tls", env[2].(map[string]any)["value"])
	assert.Equal(t, []any{"--password", redacted, "--token-file", "/t", "--verbose"}, c["args"])
	assert.Equal(t, true, got.Object["spec"].(map[string]any)["automountServiceAccountToken"])
	assert.Equal(t, map[string]any{"password": redacted, "pin.token": redacted, "apiKeys": []any{redacted, redacted}}, got.Object["data"])
	assert.Equal(t, redacted, got.Object["settings"].([]any)[0].(map[string]any)["value"])
	assert.Equal(t, map[string]any{"x": redacted}, got.Object["template"].(map[string]any)["data"])
}

func TestSanitizeObject_ExposedSecretReport(t *testing.T) {
	got := SanitizeObject(object(map[string]any{
		"apiVersion": "aquasecurity.github.io/v1alpha1", "kind": "ExposedSecretReport",
		"report": map[string]any{"secrets": []any{map[string]any{"match": "key = abcdef"}}},
	}))
	assert.NotContains(t, got.Object["report"].(map[string]any)["secrets"].([]any)[0].(map[string]any)["match"], "abcdef")
}

func TestSanitizeObject_SecretsElsewhere(t *testing.T) {
	const manifest = `{"apiVersion":"v1","kind":"Secret","data":{"x":"zzLEAK"}}`
	cases := map[string]map[string]any{
		"kapp annotation": {"kind": "ConfigMap", "metadata": map[string]any{"annotations": map[string]any{"kapp.k14s.io/original": manifest}}},
		"yaml in a ConfigMap": {"kind": "ConfigMap", "data": map[string]any{
			"m.yaml": "kind: ConfigMap\n---\nkind: Secret\nstringData:\n  x: zzLEAK\n",
			"j.json": manifest,
		}},
		"unparseable": {"kind": "ConfigMap", "data": map[string]any{"tpl": "kind: Secret\n{{ if }}\nx: zzLEAK\n"}},
		"SecretList": {"apiVersion": "v1", "kind": "SecretList", "items": []any{
			map[string]any{"data": map[string]any{"x": "zzLEAK"}},
		}},
		"stringData of a CR": {"kind": "Widget", "spec": map[string]any{"stringData": map[string]any{"x": "zzLEAK"}}},
		"helm release": {
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]any{"labels": map[string]any{"owner": "helm"}},
			"data":     map[string]any{"release": "zzLEAK"},
		},
		"Secret labels":            {"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"labels": map[string]any{"x": "zzLEAK"}}},
		"map under a secret name":  {"spec": map[string]any{"password": map[string]any{"value": "zzLEAK"}, "rootPassword": map[string]any{"plainText": []any{"zzLEAK"}}}},
		"name and list value":      {"spec": map[string]any{"vars": []any{map[string]any{"name": "password", "value": []any{"zzLEAK"}}}}},
		"a document in a document": {"kind": "ConfigMap", "data": map[string]any{"a.yaml": "inner: |\n  {\"password\":\"zzLEAK\"}\n"}},
		"stringData keeps nothing": {"kind": "Widget", "stringData": map[string]any{"name": "zzLEAK"}},
		"redis-cli args":           {"spec": map[string]any{"command": []any{"redis-cli"}, "args": []any{"-a", "zzLEAK"}}},
		"requirepass":              {"spec": map[string]any{"args": []any{"redis-server", "--requirepass", "zzLEAK"}}},
		"mysqladmin":               {"spec": map[string]any{"command": []any{"mysqladmin", "ping", "-uroot", "-pzzLEAK"}}},
		"curl":                     {"spec": map[string]any{"command": []any{"curl", "-u", "admin:zzLEAK"}}},
		"sshpass":                  {"spec": map[string]any{"command": []any{"sshpass", "-p", "zzLEAK", "ssh"}}},
	}
	for name, obj := range cases {
		b, err := json.Marshal(SanitizeObject(object(obj)).Object)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "zzLEAK", name)
	}
}

func TestSanitizeObject_Keeps(t *testing.T) {
	in := object(map[string]any{
		"kind":     "Pod",
		"metadata": map[string]any{"annotations": map[string]any{"config": "{\"replicas\": 2}", "prose": "kind: of note"}},
		"spec": map[string]any{
			"volumes":          []any{map[string]any{"secret": map[string]any{"secretName": "tls", "defaultMode": int64(420), "optional": false}}},
			"imagePullSecrets": []any{map[string]any{"name": "regcred"}},
			"passwordSecret":   map[string]any{"name": "db", "key": "password", "namespace": "ns"},
			"command":          []any{"mkdir", "-p", "/data"},
			"projected":        map[string]any{"serviceAccountToken": map[string]any{"expirationSeconds": int64(3607), "path": "token"}},
		},
		"data": map[string]any{"app.yaml": "# comment\nport: 80\nauthor: me\n"},
	})
	assert.Equal(t, in, SanitizeObject(in))
}

func TestCompilePattern(t *testing.T) {
	re, err := CompilePattern(`ACME-\d+`)
	require.NoError(t, err)
	assert.True(t, re.MatchString("ACME-1"))
	for _, bad := range []string{"x*", "", "(", "a|"} {
		_, err := CompilePattern(bad)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, "ab", Redact("ab", []*regexp.Regexp{regexp.MustCompile("x*")}))
}
