package metrics

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQuote(t *testing.T) {
	assert.Equal(t, `"a\"b\\c"`, quote(`a"b\c`))
	assert.Equal(t, `"a\nb"`, quote("a\nb"))
	assert.Equal(t, `"x\"} or vector(1) #"`, quote(`x"} or vector(1) #`))
}
