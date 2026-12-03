/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package elementsettingdata

const (
	CIMElementSettingData string = "CIM_ElementSettingData"
	ValueNotFound         string = "Value not found"
)

// IsCurrent values. On AMT, toggling IsCurrent on the association between the
// wired CIM_EthernetPort and IPS_IPv6PortSettings enables (1) or disables (2)
// IPv6 on that port.
//
// ValueMap={0, 1, 2}
//
// Values={Unknown, Is Current, Is Not Current}.
const (
	IsCurrentUnknown    IsCurrent = 0 // The current state of the setting data is unknown.
	IsCurrentCurrent    IsCurrent = 1 // The SettingData is the current configuration of the ManagedElement.
	IsCurrentNotCurrent IsCurrent = 2 // The SettingData is not the current configuration of the ManagedElement.
)

// isCurrentToString is a map of the IsCurrent enumeration.
var isCurrentToString = map[IsCurrent]string{
	IsCurrentUnknown:    "Unknown",
	IsCurrentCurrent:    "Is Current",
	IsCurrentNotCurrent: "Is Not Current",
}

// String returns a human-readable string representation of the IsCurrent enumeration.
func (i IsCurrent) String() string {
	if value, exists := isCurrentToString[i]; exists {
		return value
	}

	return ValueNotFound
}
