package apierr

import (
	"context"
	"errors"
	"net"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestFromK8sMapsStatus(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	tests := []struct {
		name string
		err  error
		want Code
	}{
		{"forbidden", apierrors.NewForbidden(gr, "p", errors.New("no")), Forbidden},
		{"not found", apierrors.NewNotFound(gr, "p"), NotFound},
		{"conflict", apierrors.NewConflict(gr, "p", errors.New("rv")), Conflict},
		{"unauthorized", apierrors.NewUnauthorized("expired"), AuthExpired},
		{"invalid", apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "p", nil), Invalid},
		{"bad request", apierrors.NewBadRequest("bad"), Invalid},
		{"net op error", &net.OpError{Op: "dial", Err: errors.New("refused")}, Unreachable},
		{"deadline", context.DeadlineExceeded, Unreachable},
		{"plain", errors.New("x"), Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FromK8s(tt.err)
			if got.Code != tt.want {
				t.Fatalf("code = %q, want %q", got.Code, tt.want)
			}
		})
	}
}

func TestErrorIsJSON(t *testing.T) {
	got := New(Conflict, "rv %s", "1").Error()
	want := `{"code":"conflict","message":"rv 1"}`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestFromK8sPassesThroughApierr(t *testing.T) {
	in := New(NotFound, "gone")
	if got := FromK8s(in); got != in {
		t.Fatalf("expected same pointer, got %v", got)
	}
}

func TestAsWrapsNonApierrAsInternal(t *testing.T) {
	if got := As(errors.New("boom")); got.Code != Internal || got.Message != "boom" {
		t.Fatalf("unexpected %+v", got)
	}
	in := New(Forbidden, "no")
	if got := As(in); got != in {
		t.Fatal("As should return *Error unchanged")
	}
}
