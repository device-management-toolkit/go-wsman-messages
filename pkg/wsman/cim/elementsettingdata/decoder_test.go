/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package elementsettingdata

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsCurrent_String(t *testing.T) {
	t.Parallel()

	tests := []struct {
		state    IsCurrent
		expected string
	}{
		{IsCurrentUnknown, "Unknown"},
		{IsCurrentCurrent, "Is Current"},
		{IsCurrentNotCurrent, "Is Not Current"},
		{IsCurrent(99), ValueNotFound},
	}

	for _, test := range tests {
		assert.Equal(t, test.expected, test.state.String())
	}
}
