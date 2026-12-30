//go:build envtest

package envtest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensions "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/SeptBlast/spar/internal/core"
	"github.com/SeptBlast/spar/internal/resources"
	"github.com/SeptBlast/spar/internal/stream"
)

// ValidateYAML against the schemas a real API server serves: live objects of
// built-in and custom types are clean, and mistakes are placed.
func TestEnvtestValidateYAML(t *testing.T) {
	ctx := context.Background()
	ns := createNamespace(t, "validate")
	installWidgetCRD(t)
	b := adminBackend(t, backendOpts{})

	_, err := adminKube.AppsV1().Deployments(ns).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Labels: map[string]string{"app": "web"}},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
			},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = adminKube.CoreV1().Services(ns).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	yamlOf := func(gvr resources.GVR, name string) string {
		o, err := b.core.Get(ctx, stream.ObjectRef{Cluster: b.id, GVR: gvr, Namespace: ns, Name: name}, core.GetOptions{})
		require.NoError(t, err)
		return o.YAML
	}
	validate := func(manifest string) core.YAMLValidation {
		v, err := b.core.ValidateYAML(ctx, b.id, manifest)
		require.NoError(t, err)
		return v
	}
	clean := func(manifest string) {
		t.Helper()
		v := validate(manifest)
		assert.True(t, v.Available, v.Reason)
		assert.Empty(t, v.Markers, manifest)
	}

	deployment := yamlOf(resources.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, "web")
	clean(deployment)
	clean(yamlOf(resources.GVR{Version: "v1", Resource: "services"}, "web"))

	broken := strings.Replace(deployment, "  replicas: 1\n", "  replicas: \"1\"\n  replica: 2\n", 1)
	require.NotEqual(t, deployment, broken)
	v := validate(broken)
	require.Len(t, v.Markers, 2, "%+v", v.Markers)
	lines := strings.Split(broken, "\n")
	assert.Contains(t, lines[v.Markers[0].Line-1], `replicas: "1"`)
	assert.Equal(t, "spec.replicas must be an integer, not string", v.Markers[0].Message)
	assert.Equal(t, `unknown field "spec.replica"`, v.Markers[1].Message)

	v = validate("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: x}\nspec:\n  template:\n    spec:\n      containers:\n      - image: nginx\n")
	var got []string
	for _, m := range v.Markers {
		got = append(got, m.Message)
	}
	assert.ElementsMatch(t, []string{
		`missing required field "spec.selector"`, `missing required field "spec.template.spec.containers[0].name"`,
	}, got)

	// A custom resource, against its CRD's schema.
	widget := "apiVersion: spar.test/v1\nkind: Widget\nmetadata: {name: w, namespace: " + ns + "}\nspec: {size: 2, labels: {a: b}, free: {x: 1}}\n"
	require.Eventually(t, func() bool { return validate(widget).Available }, 30*time.Second, 200*time.Millisecond,
		"the CRD's schema is published")
	clean(widget)
	v = validate(strings.Replace(widget, "size: 2", "size: big, colour: red", 1))
	require.Len(t, v.Markers, 2, "%+v", v.Markers)

	unknown := validate("apiVersion: nope.example/v1\nkind: Thing\n")
	assert.False(t, unknown.Available)
	assert.Contains(t, unknown.Reason, "no schema")
	assert.Empty(t, unknown.Markers)
}

func installWidgetCRD(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	preserve := true
	client, err := apiextensions.NewForConfig(adminCfg)
	require.NoError(t, err)
	_, err = client.ApiextensionsV1().CustomResourceDefinitions().Create(ctx, &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "widgets.spar.test"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "spar.test", Scope: apiextensionsv1.NamespaceScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Plural: "widgets", Singular: "widget", Kind: "Widget", ListKind: "WidgetList"},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{
				Name: "v1", Served: true, Storage: true,
				Schema: &apiextensionsv1.CustomResourceValidation{OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
					Type: "object",
					Properties: map[string]apiextensionsv1.JSONSchemaProps{
						"spec": {Type: "object", Required: []string{"size", "on"}, Properties: map[string]apiextensionsv1.JSONSchemaProps{
							"size": {Type: "integer"},
							// Required, but filled in by the server.
							"on": {Type: "boolean", Default: &apiextensionsv1.JSON{Raw: []byte("false")}},
							"labels": {Type: "object", AdditionalProperties: &apiextensionsv1.JSONSchemaPropsOrBool{
								Allows: true, Schema: &apiextensionsv1.JSONSchemaProps{Type: "string"},
							}},
							"free": {Type: "object", XPreserveUnknownFields: &preserve},
						}},
					},
				}},
			}},
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.ApiextensionsV1().CustomResourceDefinitions().Delete(ctx, "widgets.spar.test", metav1.DeleteOptions{})
	})
	dyn, err := dynamic.NewForConfig(adminCfg)
	require.NoError(t, err)
	gvr := schema.GroupVersionResource{Group: "spar.test", Version: "v1", Resource: "widgets"}
	require.Eventually(t, func() bool {
		_, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
		return err == nil
	}, 30*time.Second, 100*time.Millisecond)
}

type noOpenAPI struct{ next http.RoundTripper }

func (n noOpenAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasPrefix(r.URL.Path, "/openapi/") {
		return &http.Response{StatusCode: http.StatusForbidden, Request: r, Body: http.NoBody, Header: http.Header{}}, nil
	}
	return n.next.RoundTrip(r)
}

// Without the schema nothing fails: the editor must not block Apply.
func TestEnvtestValidateYAMLWithoutASchema(t *testing.T) {
	b := adminBackend(t, backendOpts{wrap: func(next http.RoundTripper) http.RoundTripper { return noOpenAPI{next} }})
	v, err := b.core.ValidateYAML(context.Background(), b.id, "apiVersion: v1\nkind: ConfigMap\n")
	require.NoError(t, err)
	assert.False(t, v.Available)
	assert.Contains(t, v.Reason, "could not be read")
	assert.Empty(t, v.Markers)
}
