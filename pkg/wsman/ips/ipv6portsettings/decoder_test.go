/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package ipv6portsettings

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWiredInstanceID(t *testing.T) {
	assert.Equal(t, "Intel(r) IPS IPv6 Settings 0", WiredInstanceID)
}

func TestAddressType_String(t *testing.T) {
	tests := []struct {
		value    AddressType
		expected string
	}{
		{AddressTypeLinkLocal, "Link local"},
		{AddressTypeRouterAdvertised, "Router advertised"},
		{AddressTypeDHCPv6, "DHCPv6"},
		{AddressTypeStatic, "Static"},
		{AddressTypeNotOwnedByFirmware, "Not owned by firmware"},
		{AddressType(9), "Unknown (9)"},
		{AddressType(-1), "Unknown (-1)"},
	}

	for _, test := range tests {
		assert.Equal(t, test.expected, test.value.String())
	}
}

func TestAddressState_String(t *testing.T) {
	tests := []struct {
		value    AddressState
		expected string
	}{
		{AddressStateDADInProgress, "DAD in progress"},
		{AddressStateValid, "Valid"},
		{AddressStateDeprecated, "Deprecated"},
		{AddressStatePreferredOrDeprecated, "Preferred or deprecated"},
		{AddressStateExpired, "Expired"},
		{AddressStateDuplicate, "Duplicate"},
		{AddressStateNotOwnedByFirmware, "Not owned by firmware"},
		{AddressState(7), "Unknown (7)"},
	}

	for _, test := range tests {
		assert.Equal(t, test.expected, test.value.String())
	}
}

func TestParseAddressInfo(t *testing.T) {
	result := ParseAddressInfo([]string{"fe80::a8bb:ccff:fedd:eeff,0,1", "2001:db8::5,1,2", "garbage", "", "fd00::1,9,9"})

	assert.Equal(t, []AddressInfo{
		{Address: "fe80::a8bb:ccff:fedd:eeff", Type: AddressTypeLinkLocal, State: AddressStateValid},
		{Address: "2001:db8::5", Type: AddressTypeRouterAdvertised, State: AddressStateDeprecated},
		{Address: "fd00::1", Type: AddressType(9), State: AddressState(9)},
	}, result)
	assert.Equal(t, "Unknown (9)", result[2].Type.String())
}

func TestParseAddressInfo_RealAMTValues(t *testing.T) {
	// Values as returned by AMT 18.1.18 (uppercase hex, state 3). The address
	// string must be preserved exactly as sent.
	result := ParseAddressInfo([]string{"FE80::7E0:99FD:734C:8E3A,0,3", "2001:DB8:0:1:7E0:99FD:734C:8E3A,1,3"})

	assert.Equal(t, []AddressInfo{
		{Address: "FE80::7E0:99FD:734C:8E3A", Type: AddressTypeLinkLocal, State: AddressStatePreferredOrDeprecated},
		{Address: "2001:DB8:0:1:7E0:99FD:734C:8E3A", Type: AddressTypeRouterAdvertised, State: AddressStatePreferredOrDeprecated},
	}, result)
}

func TestParseAddressInfo_SkipsInvalidEntries(t *testing.T) {
	result := ParseAddressInfo([]string{
		"::,0,1",               // unspecified address only
		"::",                   // unspecified, no fields
		"   ",                  // whitespace
		"fe80::1,0",            // too few fields
		"fe80::1,0,1,2",        // too many fields
		"fe80::1,x,1",          // non-numeric type
		"fe80::1,0,y",          // non-numeric state
		"not-an-ip,0,1",        // not an IPv6 address
		"192.168.1.10,0,1",     // IPv4 address
		"::ffff:192.0.2.1,0,1", // IPv4-mapped address
		"fe80::1%eth0,0,1",     // zone-suffixed address
		" FE80::1 , 0 , 1 ",    // surrounding whitespace is tolerated
	})

	assert.Equal(t, []AddressInfo{
		{Address: "FE80::1", Type: AddressTypeLinkLocal, State: AddressStateValid},
	}, result)
}

func TestParseAddressInfo_Empty(t *testing.T) {
	assert.Empty(t, ParseAddressInfo(nil))
	assert.Empty(t, ParseAddressInfo([]string{}))
}

func TestAddressInfo_MarshalJSON(t *testing.T) {
	info := AddressInfo{Address: "FE80::7E0:99FD:734C:8E3A", Type: AddressTypeLinkLocal, State: AddressStatePreferredOrDeprecated}

	b, err := json.Marshal(info)
	assert.NoError(t, err)
	assert.JSONEq(t, `{"address":"FE80::7E0:99FD:734C:8E3A","type":"Link local","state":"Preferred or deprecated"}`, string(b))

	b, err = json.Marshal([]AddressInfo{{Address: "fd00::1", Type: AddressType(9), State: AddressState(8)}})
	assert.NoError(t, err)
	assert.JSONEq(t, `[{"address":"fd00::1","type":"Unknown (9)","state":"Unknown (8)"}]`, string(b))
}
