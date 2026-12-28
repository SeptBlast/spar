package ops

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func newTestChunkWriter() (*chunkWriter, *[][]byte) {
	var chunks [][]byte
	// The period is never reached: tests call flush, which the timer runs.
	return &chunkWriter{period: time.Hour, out: func(b []byte) { chunks = append(chunks, b) }}, &chunks
}

func requireValidChunks(t *testing.T, chunks [][]byte, want []byte) {
	t.Helper()
	for i, c := range chunks {
		if !utf8.Valid(c) {
			t.Fatalf("chunk %d splits a character", i)
		}
		if len(c) > execMaxChunk {
			t.Fatalf("chunk %d has %d bytes", i, len(c))
		}
	}
	if got := bytes.Join(chunks, nil); !bytes.Equal(got, want) {
		t.Fatalf("got %d bytes, want %d", len(got), len(want))
	}
}

func TestExecChunkBoundaryKeepsCharactersWhole(t *testing.T) {
	for _, char := range []string{"é", "─", "😀"} {
		for cut := 1; cut < len(char); cut++ {
			w, chunks := newTestChunkWriter()
			data := []byte(strings.Repeat("a", execMaxChunk-cut) + char + "tail")
			if _, err := w.Write(data); err != nil {
				t.Fatal(err)
			}
			w.close()
			requireValidChunks(t, *chunks, data)
		}
	}
}

func TestExecTimerFlushHoldsIncompleteCharacter(t *testing.T) {
	w, chunks := newTestChunkWriter()
	char := []byte("😀")
	for _, part := range [][]byte{append([]byte("ok"), char[0]), char[1:3], char[3:]} {
		if _, err := w.Write(part); err != nil {
			t.Fatal(err)
		}
		w.flush()
	}
	requireValidChunks(t, *chunks, []byte("ok😀"))
	w.close()
}

func TestExecCloseFlushesIncompleteCharacter(t *testing.T) {
	w, chunks := newTestChunkWriter()
	data := []byte("ok\xe2\x94")
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	w.close()
	if got := bytes.Join(*chunks, nil); !bytes.Equal(got, data) {
		t.Fatalf("got %q, want %q", got, data)
	}
}
