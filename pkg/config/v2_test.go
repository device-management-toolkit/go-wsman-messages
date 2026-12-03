/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestWiredIPv6EnabledUnmarshal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		yaml string
		want *bool
	}{
		{name: "absent stays nil", yaml: "dhcpEnabled: true\n", want: nil},
		{name: "explicit true", yaml: "ipv6Enabled: true\n", want: boolPtr(true)},
		{name: "explicit false", yaml: "ipv6Enabled: false\n", want: boolPtr(false)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var w Wired

			require.NoError(t, yaml.Unmarshal([]byte(tc.yaml), &w))

			if tc.want == nil {
				require.Nil(t, w.IPv6Enabled)

				return
			}

			require.NotNil(t, w.IPv6Enabled)
			require.Equal(t, *tc.want, *w.IPv6Enabled)
		})
	}
}

func TestWiredIPv6EnabledMarshal(t *testing.T) {
	t.Parallel()

	out, err := yaml.Marshal(Wired{})
	require.NoError(t, err)
	require.False(t, strings.Contains(string(out), "ipv6Enabled"), "nil IPv6Enabled must be omitted: %s", out)

	out, err = yaml.Marshal(Wired{IPv6Enabled: boolPtr(false)})
	require.NoError(t, err)
	require.Contains(t, string(out), "ipv6Enabled: false")
}

func boolPtr(b bool) *bool { return &b }
