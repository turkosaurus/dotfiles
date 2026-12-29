package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFinalLineKeepsLastFrame(t *testing.T) {
	var f finalLine
	for _, frame := range []string{"\r▀ syncing x (0s)", "\r ▀ syncing x (0s)", "\r      ", "\r INFO  x up to date\n"} {
		_, err := f.Write([]byte(frame))
		assert.NoError(t, err)
	}
	assert.Equal(t, "INFO  x up to date", f.last())
	assert.Equal(t, "", (&finalLine{}).last(), "nothing drawn")
}
