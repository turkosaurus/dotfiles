package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExitWithCode(t *testing.T) {
	err := exitWith(125)
	var ee exitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 125, ee.code)
	assert.Empty(t, err.Error(), "Error() should be empty so main prints nothing")
}
