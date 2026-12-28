package cluster

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	testingclock "k8s.io/utils/clock/testing"

	"github.com/SeptBlast/spar/internal/apierr"
)

// gatedDial is a Connector whose dials block while a gate is installed.
type gatedDial struct {
	started chan struct{}
	release chan error
}

func newGate() *gatedDial {
	return &gatedDial{started: make(chan struct{}), release: make(chan error, 1)}
}

func (g *gatedDial) dial() (*Conn, error) {
	g.started <- struct{}{}
	if err := <-g.release; err != nil {
		return nil, err
	}
	return &Conn{}, nil
}

func TestDisconnectWinsOverConnectInFlight(t *testing.T) {
	for name, dialErr := range map[string]error{"success": nil, "failure": errors.New("dial tcp: refused")} {
		t.Run(name, func(t *testing.T) {
			fc := testingclock.NewFakeClock(time.Unix(1000, 0))
			var gate *gatedDial
			rec := &recorder{}
			m := newMgr(t, rec, ManagerOptions{Clock: fc, Connector: func(Context) (*Conn, error) {
				if gate == nil {
					return &Conn{}, nil
				}
				return gate.dial()
			}}, writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser))
			// Previously ready, so a failed reconnect would be retried.
			_, err := m.Connect(context.Background(), "a")
			require.NoError(t, err)
			m.Disconnect("a")

			gate = newGate()
			defer func() { gate.release <- dialErr }() // lets the abandoned dial end
			result := make(chan error, 1)
			go func() {
				_, err := m.Connect(context.Background(), "a")
				result <- err
			}()
			<-gate.started
			before := len(m.retryDelays("a"))
			m.Disconnect("a")

			// The superseded Connect returns while the dial is still blocked.
			select {
			case err := <-result:
				ae := apierr.As(err)
				assert.Equal(t, apierr.Unreachable, ae.Code)
				assert.Contains(t, ae.Message, "disconnected")
			case <-time.After(2 * time.Second):
				t.Fatal("Connect not cancelled by Disconnect")
			}
			assert.Equal(t, Disconnected, m.List()[0].State)
			assert.Len(t, m.retryDelays("a"), before)
			_, ok := m.Get("a")
			assert.False(t, ok)
			states := rec.states()
			assert.Equal(t, Disconnected, states[len(states)-1])
		})
	}
}

func TestCancelledRetryDoesNotDial(t *testing.T) {
	calls := 0
	m := newMgr(t, &recorder{}, ManagerOptions{Connector: func(Context) (*Conn, error) {
		calls++
		return &Conn{}, nil
	}}, writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser))
	stop := make(chan struct{})
	close(stop)
	_, err := m.connect(context.Background(), "a", stop)
	require.Error(t, err)
	assert.Zero(t, calls)
}

func TestMarkUnreachableKeepsConnAndResumesOnIt(t *testing.T) {
	fc := testingclock.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	var dialErr error
	rec := &recorder{}
	m := newMgr(t, rec, ManagerOptions{Clock: fc, Connector: func(Context) (*Conn, error) {
		if dialErr != nil {
			return nil, dialErr
		}
		return &Conn{}, nil
	}}, writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser))
	hooks := 0
	m.OnDisconnect(func(string, *Conn) { hooks++ })
	assert.Empty(t, m.List()[0].LastReadyAt)
	conn, err := m.Connect(context.Background(), "a")
	require.NoError(t, err)
	assert.Equal(t, "2026-01-02T03:04:05Z", m.List()[0].LastReadyAt)

	m.MarkUnreachable("a", &Conn{}, "late report from another conn")
	assert.Equal(t, Ready, m.List()[0].State)

	fc.Step(time.Minute)
	m.MarkUnreachable("a", conn, "no route to host")
	info := m.List()[0]
	assert.Equal(t, Unreachable, info.State)
	assert.Equal(t, "no route to host", info.Message)
	assert.Equal(t, "2026-01-02T03:05:05Z", info.LastReadyAt)
	assert.True(t, conn.Retained())
	_, ok := m.Get("a")
	assert.False(t, ok)
	assert.Equal(t, []time.Duration{time.Second}, m.retryDelays("a"))

	// A failed retry keeps the connection; a successful one resumes on it.
	dialErr = errors.New("dial tcp: refused")
	_, err = m.Connect(context.Background(), "a")
	require.Error(t, err)
	assert.True(t, conn.Retained())
	dialErr = nil
	got, err := m.Connect(context.Background(), "a")
	require.NoError(t, err)
	assert.Same(t, conn, got)
	assert.False(t, conn.Retained())
	assert.Zero(t, hooks)
}

func TestAuthExpiryOfRetainedConnDropsIt(t *testing.T) {
	m := newMgr(t, &recorder{}, ManagerOptions{Connector: func(Context) (*Conn, error) { return &Conn{}, nil },
		Clock: testingclock.NewFakeClock(time.Unix(1000, 0))},
		writeKubeconfig(t, "a", "https://127.0.0.1:1", tokenUser))
	hooks := 0
	m.OnDisconnect(func(string, *Conn) { hooks++ })
	conn, err := m.Connect(context.Background(), "a")
	require.NoError(t, err)
	m.MarkUnreachable("a", conn, "down")
	m.MarkAuthExpired("a", conn, "401")
	assert.Equal(t, AuthExpired, m.List()[0].State)
	assert.False(t, conn.Retained())
	assert.Equal(t, 1, hooks)
}

func TestMarkUnreachableExecContextDropsConnWithoutRetry(t *testing.T) {
	user := `    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/false
      interactiveMode: Never`
	m := newMgr(t, &recorder{}, ManagerOptions{Connector: func(Context) (*Conn, error) { return &Conn{}, nil }},
		writeKubeconfig(t, "a", "https://127.0.0.1:1", user))
	var dropped []*Conn
	m.OnDisconnect(func(_ string, c *Conn) { dropped = append(dropped, c) })
	conn, err := m.Connect(context.Background(), "a")
	require.NoError(t, err)
	m.MarkUnreachable("a", conn, "down")
	assert.Equal(t, Unreachable, m.List()[0].State)
	assert.False(t, conn.Retained())
	assert.Equal(t, []*Conn{conn}, dropped)
	assert.Empty(t, m.retryDelays("a"))
}
