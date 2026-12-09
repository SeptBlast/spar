// Package event defines the envelope streamed from backend to UI.
package event

import "github.com/SeptBlast/spar/internal/apierr"

// Event is a single message pushed to the UI. Only the fields relevant to
// Type are populated.
type Event struct {
	Type      string         `json:"type"`
	SubID     string         `json:"subId,omitempty"`
	SessionID string         `json:"sessionId,omitempty"`
	Columns   any            `json:"columns,omitempty"`
	Rows      any            `json:"rows,omitempty"`
	Added     any            `json:"added,omitempty"`
	Updated   any            `json:"updated,omitempty"`
	Removed   []string       `json:"removed,omitempty"`
	Object    map[string]any `json:"object,omitempty"`
	Cluster   any            `json:"cluster,omitempty"`
	Data      string         `json:"data,omitempty"`
	Lines     []string       `json:"lines,omitempty"`
	Error     *apierr.Error  `json:"error,omitempty"`
	// PortForward is set on "port-forward" events (an ops.PortForward).
	PortForward any `json:"portForward,omitempty"`
}

// Emitter delivers an Event to the UI.
type Emitter func(Event)
