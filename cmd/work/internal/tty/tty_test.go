package tty

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEscapeUnsafeKeepsText(t *testing.T) {
	in := "plain\ttab\nnew line é 日本"
	assert.Equal(t, in, Escape(in), "Escape changed safe text")
	assert.Equal(t, `a\x{ff}b`, Escape("a\xffb"), "invalid byte")
}
