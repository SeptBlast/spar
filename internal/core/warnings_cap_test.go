package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Over the cap pods are kept first, as their rows show a marker.
func TestCapWarningsKeepsPods(t *testing.T) {
	at := func(m int) time.Time { return time.Unix(int64(m)*60, 0) }
	in := []ObjectWarning{
		{Kind: "Node", Name: "n", LastSeen: at(9)},
		{Kind: "Pod", Name: "old", LastSeen: at(1)},
		{Kind: "Job", Name: "j", LastSeen: at(8)},
		{Kind: "Pod", Name: "new", LastSeen: at(5)},
	}
	names := func(list []ObjectWarning) (out []string) {
		for _, w := range list {
			out = append(out, w.Name)
		}
		return out
	}
	assert.Equal(t, []string{"n", "new", "old"}, names(capWarnings(append([]ObjectWarning{}, in...), 3)))
	assert.Equal(t, []string{"n", "j", "new", "old"}, names(capWarnings(in, 4)))
}
