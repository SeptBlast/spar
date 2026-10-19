package stream

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
)

func TestMatcherSearchAcrossFields(t *testing.T) {
	r := Row{Name: "Api-Server", Namespace: "Prod", Cells: []string{"Running", "3"}, Labels: map[string]string{"app": "Shop"}}
	for _, s := range []string{"", "api-s", "PROD", "app=shop", "runn"} {
		m, err := Matcher(Query{Search: s})
		require.NoError(t, err)
		require.True(t, m(r), s)
	}
	m, _ := Matcher(Query{Search: "nomatch"})
	require.False(t, m(r))
}

func TestMatcherBadSelectorInvalid(t *testing.T) {
	_, err := Matcher(Query{LabelSelector: "a in ("})
	require.Error(t, err)
	ae := apierr.As(err)
	require.NotNil(t, ae)
	require.Equal(t, apierr.Invalid, ae.Code)
}

func TestMatcherLabelSelector(t *testing.T) {
	m, err := Matcher(Query{LabelSelector: "app=x"})
	require.NoError(t, err)
	require.True(t, m(Row{Labels: map[string]string{"app": "x"}}))
	require.False(t, m(Row{Labels: map[string]string{"app": "y"}}))
}

func TestMatcherNamespaceSetIgnoresClusterScoped(t *testing.T) {
	m, err := Matcher(Query{Namespaces: []string{"a"}})
	require.NoError(t, err)
	require.True(t, m(Row{Namespace: "a"}))
	require.False(t, m(Row{Namespace: "b"}))
	require.True(t, m(Row{Namespace: ""}))
}

func TestBuildRowFromMetadata(t *testing.T) {
	ts := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	pm := &metav1.PartialObjectMetadata{}
	pm.APIVersion, pm.Kind = "v1", "Pod"
	pm.Name, pm.Namespace, pm.UID, pm.ResourceVersion = "p", "ns", "u1", "7"
	pm.CreationTimestamp = ts
	pm.Labels = map[string]string{"a": "b"}
	cols := []resources.ColumnDef{{Value: func(u *unstructured.Unstructured) string { return u.GetName() }}}
	row := BuildRow("c1", pm, cols)
	require.Equal(t, "c1/u1", row.Key)
	require.Equal(t, "u1", row.UID)
	require.Equal(t, "ns", row.Namespace)
	require.Equal(t, "7", row.ResourceVersion)
	require.Equal(t, []string{"p"}, row.Cells)
	require.Equal(t, "b", row.Labels["a"])
	require.True(t, row.CreatedAt.Equal(ts.Time))

	u := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "x"}}}
	row = BuildRow("c", u, nil)
	require.NotNil(t, row.Cells)
	require.NotNil(t, row.Labels)
	b, _ := json.Marshal(row)
	require.Contains(t, string(b), `"cells":[]`)
	require.Contains(t, string(b), `"labels":{}`)
}
