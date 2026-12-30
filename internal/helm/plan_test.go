package helm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const before = `---
# Source: c/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: same
data:
  a: "1"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  replicas: 2
---
apiVersion: v1
kind: Service
metadata:
  name: gone
  namespace: team
---
apiVersion: v1
kind: Secret
metadata:
  name: creds
data:
  keep: a2VlcA==
  rotate: b2xkc2VjcmV0
`

const after = `---
# Source: c/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: same
  namespace: team
data:
  a: "1"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  replicas: 0
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: new
---
apiVersion: v1
kind: Secret
metadata:
  name: creds
data:
  keep: a2VlcA==
  rotate: bmV3c2VjcmV0
`

func TestDiffManifests(t *testing.T) {
	d := diffManifests(before, after, "team", manifestKeeps)

	got := map[string]string{}
	for _, c := range d.changes {
		got[c.Kind+"/"+c.Name] = c.Change
	}
	// An explicit release namespace is not a change of identity.
	assert.Equal(t, map[string]string{
		"ConfigMap/same": Changed, "Deployment/web": Changed, "ConfigMap/new": Added,
		"Service/gone": Removed, "Secret/creds": Changed,
	}, got)
	assert.ElementsMatch(t, []string{"Deployment team/web is scaled to zero", "Service team/gone is deleted"}, d.risks)

	for _, c := range d.changes {
		if c.Kind == "Secret" {
			assert.Contains(t, c.New, "rotate: '*** (changed)'")
			assert.Contains(t, c.New, "keep: '***'")
			assert.Contains(t, c.Current, "rotate: '***'")
		}
	}
	for _, text := range []string{d.current, d.next} {
		assert.NotContains(t, text, "b2xkc2VjcmV0")
		assert.NotContains(t, text, "bmV3c2VjcmV0")
		assert.Contains(t, text, "# Source: c/templates/cm.yaml")
	}
}

func TestDiffManifestsUnchangedIsSafe(t *testing.T) {
	d := diffManifests(before, before, "team", manifestKeeps)
	require.Empty(t, d.changes)
	assert.Empty(t, d.risks)
}

func TestMaskManifestLooksIntoLists(t *testing.T) {
	out := maskManifest(`apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Secret
    metadata: {name: x}
    stringData: {token: hunter2}
`, "team")
	assert.NotContains(t, out, "hunter2")
}

// What has items is a list to Helm, whatever its kind.
func TestDiffManifestsFlattensAnyItems(t *testing.T) {
	d := diffManifests("apiVersion: v1\nkind: Stack\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: s}, data: {k: b2xk}}\n",
		"", "team", manifestKeeps)
	assert.Equal(t, []string{"Secret team/s is deleted"}, d.risks)
	assert.NotContains(t, d.current, "b2xk")
}

// Helm deletes and scales a List's items one by one.
func TestDiffManifestsLooksIntoLists(t *testing.T) {
	const before = `apiVersion: v1
kind: List
items:
- {apiVersion: apps/v1, kind: Deployment, metadata: {name: web}, spec: {replicas: 3}}
- {apiVersion: v1, kind: Service, metadata: {name: svc}}
- apiVersion: v1
  kind: List
  items:
  - {apiVersion: v1, kind: Secret, metadata: {name: s}, data: {k: b2xk}}
`
	const after = `apiVersion: v1
kind: List
items:
- {apiVersion: apps/v1, kind: Deployment, metadata: {name: web}, spec: {replicas: 0}}
- {apiVersion: v1, kind: Secret, metadata: {name: s}, data: {k: bmV3}}
`
	d := diffManifests(before, after, "team", manifestKeeps)
	assert.ElementsMatch(t, []string{"Deployment team/web is scaled to zero", "Service team/svc is deleted"}, d.risks)
	changes := map[string]string{}
	for _, c := range d.changes {
		changes[c.Kind] = c.Change
		if c.Kind == "Secret" {
			assert.Contains(t, c.New, "*** (changed)")
		}
		assert.NotContains(t, c.Current+c.New, "bmV3")
	}
	assert.Equal(t, map[string]string{"Deployment": Changed, "Service": Removed, "Secret": Changed}, changes)
}

func TestDiffManifestsKeptByResourcePolicy(t *testing.T) {
	d := diffManifests("apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: {name: d, annotations: {helm.sh/resource-policy: keep}}\n", "", "team", manifestKeeps)
	require.Len(t, d.changes, 1)
	assert.Equal(t, Kept, d.changes[0].Change)
	assert.Empty(t, d.risks)
}

// The UI selects changes by ID, also those with nothing else to tell them
// apart.
func TestChangeIDsAreDistinct(t *testing.T) {
	const cm = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: twice\ndata:\n  a: "
	d := diffManifests("", "---\n"+cm+"one\n---\n"+cm+"two\n---\n{unreadable\n", "team", manifestKeeps)
	require.Len(t, d.changes, 3)
	ids := []string{d.changes[0].ID, d.changes[1].ID, d.changes[2].ID}
	assert.Equal(t, []string{"/ConfigMap/team/twice", "/ConfigMap/team/twice#1", "unparsed/2"}, ids)
}
