/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package ipv6portsettings

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
)

const (
	IPSIPv6PortSettings string = "IPS_IPv6PortSettings"
	// WiredInstanceID is the InstanceID of the IPv6 settings for the wired interface.
	WiredInstanceID string = "Intel(r) IPS IPv6 Settings 0"
)

const (
	AddressTypeLinkLocal AddressType = iota
	AddressTypeRouterAdvertised
	AddressTypeDHCPv6
	AddressTypeStatic
	AddressTypeNotOwnedByFirmware
)

// addressTypeToString is a map of AddressType value to string.
var addressTypeToString = map[AddressType]string{
	AddressTypeLinkLocal:          "Link local",
	AddressTypeRouterAdvertised:   "Router advertised",
	AddressTypeDHCPv6:             "DHCPv6",
	AddressTypeStatic:             "Static",
	AddressTypeNotOwnedByFirmware: "Not owned by firmware",
}

// String returns a human-readable string representation of the AddressType enumeration.
func (a AddressType) String() string {
	if s, ok := addressTypeToString[a]; ok {
		return s
	}

	return fmt.Sprintf("Unknown (%d)", int(a))
}

const (
	AddressStateDADInProgress AddressState = iota
	AddressStateValid
	AddressStateDeprecated
	AddressStatePreferredOrDeprecated
	AddressStateExpired
	AddressStateDuplicate
	AddressStateNotOwnedByFirmware
)

// addressStateToString is a map of AddressState value to string.
var addressStateToString = map[AddressState]string{
	AddressStateDADInProgress:         "DAD in progress",
	AddressStateValid:                 "Valid",
	AddressStateDeprecated:            "Deprecated",
	AddressStatePreferredOrDeprecated: "Preferred or deprecated",
	AddressStateExpired:               "Expired",
	AddressStateDuplicate:             "Duplicate",
	AddressStateNotOwnedByFirmware:    "Not owned by firmware",
}

// String returns a human-readable string representation of the AddressState enumeration.
func (a AddressState) String() string {
	if s, ok := addressStateToString[a]; ok {
		return s
	}

	return fmt.Sprintf("Unknown (%d)", int(a))
}

// MarshalJSON emits the address with Type and State as their names.
func (a AddressInfo) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Address string `json:"address"`
		Type    string `json:"type"`
		State   string `json:"state"`
	}{
		Address: a.Address,
		Type:    a.Type.String(),
		State:   a.State.String(),
	})
}

// addressInfoFields is the number of comma-separated fields in a CurrentAddressInfo entry.
const addressInfoFields = 3

// ParseAddressInfo decodes CurrentAddressInfo entries of the form
// "<address>,<type>,<state>". Empty, unspecified ("::"), and malformed entries
// are skipped, as are IPv4 addresses, IPv4-mapped IPv6 addresses
// (::ffff:192.0.2.1) and zone-suffixed addresses (fe80::1%eth0). Hex digits are accepted in either case and the address string is
// kept exactly as AMT sent it.
func ParseAddressInfo(entries []string) []AddressInfo {
	result := make([]AddressInfo, 0, len(entries))

	for _, entry := range entries {
		fields := strings.Split(entry, ",")
		if len(fields) != addressInfoFields {
			continue
		}

		address := strings.TrimSpace(fields[0])

		ip := net.ParseIP(address)
		if ip == nil || ip.To4() != nil || ip.IsUnspecified() {
			continue
		}

		addressType, err := strconv.Atoi(strings.TrimSpace(fields[1]))
		if err != nil {
			continue
		}

		addressState, err := strconv.Atoi(strings.TrimSpace(fields[2]))
		if err != nil {
			continue
		}

		result = append(result, AddressInfo{
			Address: address,
			Type:    AddressType(addressType),
			State:   AddressState(addressState),
		})
	}

	return result
}
