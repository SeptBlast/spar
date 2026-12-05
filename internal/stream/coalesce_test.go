package stream

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func row(k, rv string) Row { return Row{Key: k, ResourceVersion: rv} }

func TestCoalesceAddUpdateIsAdd(t *testing.T) {
	c := NewCoalescer(10)
	c.Add(row("a", "1"))
	c.Update(row("a", "2"))
	add, upd, rem, of := c.Flush()
	require.Len(t, add, 1)
	require.Equal(t, "2", add[0].ResourceVersion)
	require.Empty(t, upd)
	require.Empty(t, rem)
	require.False(t, of)
}

func TestCoalesceAddRemoveCancels(t *testing.T) {
	c := NewCoalescer(10)
	c.Add(row("a", "1"))
	c.Remove("a")
	add, upd, rem, _ := c.Flush()
	require.NotNil(t, add)
	require.NotNil(t, upd)
	require.NotNil(t, rem)
	require.Empty(t, add)
	require.Empty(t, upd)
	require.Empty(t, rem)
}

func TestCoalesceUpdateRemoveIsRemove(t *testing.T) {
	c := NewCoalescer(10)
	c.Update(row("a", "1"))
	c.Remove("a")
	add, upd, rem, _ := c.Flush()
	require.Empty(t, add)
	require.Empty(t, upd)
	require.Equal(t, []string{"a"}, rem)
}

func TestCoalesceRemoveAddIsUpdate(t *testing.T) {
	c := NewCoalescer(10)
	c.Remove("a")
	c.Add(row("a", "2"))
	_, upd, rem, _ := c.Flush()
	require.Len(t, upd, 1)
	require.Empty(t, rem)
}

func TestCoalesceSortedAndReset(t *testing.T) {
	c := NewCoalescer(10)
	c.Add(row("b", "1"))
	c.Add(row("a", "1"))
	add, _, _, _ := c.Flush()
	require.Equal(t, "a", add[0].Key)
	add, _, _, _ = c.Flush()
	require.Empty(t, add)
}

func TestCoalesceOverflow(t *testing.T) {
	c := NewCoalescer(3)
	for _, k := range []string{"a", "b", "c", "d"} {
		c.Add(row(k, "1"))
	}
	add, upd, rem, of := c.Flush()
	require.True(t, of)
	require.Empty(t, add)
	require.Empty(t, upd)
	require.Empty(t, rem)
	c.Add(row("e", "1"))
	add, _, _, of = c.Flush()
	require.False(t, of)
	require.Len(t, add, 1)
}
