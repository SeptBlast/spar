package cache

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/SeptBlast/spar/internal/apierr"
	"github.com/SeptBlast/spar/internal/resources"
	authv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

var podsGVR = resources.GVR{Version: "v1", Resource: "pods"}

// ssarClient returns a fake clientset whose SSAR answers come from allow,
// which receives the requested namespace and verb.
func ssarClient(allow func(ns, verb string) bool) *fake.Clientset {
	c := fake.NewSimpleClientset()
	c.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
		ra := r.Spec.ResourceAttributes
		out := r.DeepCopy()
		out.Status.Allowed = allow(ra.Namespace, ra.Verb)
		return true, out, nil
	})
	return c
}

func TestScopeClusterWideAllowed(t *testing.T) {
	c := ssarClient(func(ns, verb string) bool { return ns == "" })
	got, err := Scopes(context.Background(), c, podsGVR, true, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("got %v, want [\"\"]", got)
	}
}

func TestScopeFallsBackToPermittedNamespaces(t *testing.T) {
	c := ssarClient(func(ns, verb string) bool {
		return ns == "uat" || ns == "dev" || (ns == "ro" && verb == "list")
	})
	got, err := Scopes(context.Background(), c, podsGVR, true, []string{"uat", "ro", "prod", "dev", "uat"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"uat", "dev"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestScopeAllNamespacesDeniedIsForbidden(t *testing.T) {
	c := ssarClient(func(ns, verb string) bool { return false })

	_, err := Scopes(context.Background(), c, podsGVR, true, nil)
	assertForbidden(t, err, "no cluster-wide access to pods; select a namespace")

	_, err = Scopes(context.Background(), c, podsGVR, true, []string{"a", "b"})
	assertForbidden(t, err, "no access to pods in namespaces a,b")
}

func assertForbidden(t *testing.T, err error, msg string) {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != apierr.Forbidden {
		t.Fatalf("err = %v, want forbidden", err)
	}
	if ae.Message != msg {
		t.Fatalf("message = %q, want %q", ae.Message, msg)
	}
}

func TestScopeClusterScopedKind(t *testing.T) {
	c := ssarClient(func(ns, verb string) bool { return false })
	got, err := Scopes(context.Background(), c, resources.GVR{Version: "v1", Resource: "nodes"}, false, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("got %v, want [\"\"]", got)
	}
}

func TestScopeSSARErrorPropagates(t *testing.T) {
	c := fake.NewSimpleClientset()
	c.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("boom")
	})
	_, err := Scopes(context.Background(), c, podsGVR, true, []string{"a"})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != apierr.Internal {
		t.Fatalf("err = %v, want internal", err)
	}
}
