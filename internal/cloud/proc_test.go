//go:build unix

package cloud_test

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SeptBlast/spar/internal/cloud"
	"github.com/SeptBlast/spar/internal/cloud/cloudtest"
)

// M1: cancelling ends the whole process tree, not only the wrapper script.
func TestCancelKillsGrandchildren(t *testing.T) {
	f := cloudtest.New(t)
	f.Out("aws configure list-profiles", "default\n")
	f.Hang("aws configure list-profiles", 30)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (&cloud.Client{}).Scopes(ctx, cloud.AWS)
		done <- err
	}()
	require.Eventually(t, func() bool { return f.ChildPID() > 0 }, 5*time.Second, 10*time.Millisecond)
	pid := f.ChildPID()
	require.NoError(t, syscall.Kill(pid, 0))
	cancel()
	require.Error(t, <-done)
	gone := assert.Eventually(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) },
		5*time.Second, 20*time.Millisecond, "the child outlived the cancel")
	if !gone {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
