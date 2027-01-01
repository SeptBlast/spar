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
	Forward   any            `json:"forward,omitempty"`
	Data      string         `json:"data,omitempty"`
	Lines     []string       `json:"lines,omitempty"`
	// Source names the "pod/container" the Lines of a multi-pod log session
	// come from, or the source SourceState reports on.
	Source      string        `json:"source,omitempty"`
	SourceState string        `json:"sourceState,omitempty"`
	Error       *apierr.Error `json:"error,omitempty"`
	// AI is the payload of the session-data events of an AI session.
	AI any `json:"ai,omitempty"`
}

// Emitter delivers an Event to the UI.
type Emitter func(Event)
