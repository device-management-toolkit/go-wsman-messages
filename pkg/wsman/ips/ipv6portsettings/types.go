/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package ipv6portsettings

import (
	"encoding/xml"

	"github.com/device-management-toolkit/go-wsman-messages/v2/internal/message"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/common"
)

type (
	Response struct {
		*client.Message
		XMLName xml.Name       `xml:"Envelope"`
		Header  message.Header `xml:"Header"`
		Body    Body           `xml:"Body"`
	}

	Body struct {
		XMLName           xml.Name         `xml:"Body"`
		GetResponse       IPv6PortSettings `xml:"IPS_IPv6PortSettings"`
		PullResponse      PullResponse
		EnumerateResponse common.EnumerateResponse
	}

	IPv6PortSettings struct {
		XMLName xml.Name `xml:"IPS_IPv6PortSettings"`
		// CurrentAddressInfo lists the IPv6 addresses currently held by the
		// interface. AMT returns one element per address, each formatted as
		// "<address>,<AddressType>,<AddressState>". Use ParseAddressInfo to decode.
		CurrentAddressInfo   []string `xml:"CurrentAddressInfo,omitempty"`
		CurrentDefaultRouter string   `xml:"CurrentDefaultRouter,omitempty"`
		CurrentPrimaryDNS    string   `xml:"CurrentPrimaryDNS,omitempty"`
		CurrentSecondaryDNS  string   `xml:"CurrentSecondaryDNS,omitempty"`
		DefaultRouter        string   `xml:"DefaultRouter,omitempty"`
		ElementName          string   `xml:"ElementName,omitempty"`
		IPv6Address          string   `xml:"IPv6Address,omitempty"`
		InstanceID           string   `xml:"InstanceID,omitempty"`
		InterfaceIDType      int      `xml:"InterfaceIDType"`
		ManualInterfaceID    string   `xml:"ManualInterfaceID,omitempty"`
		PrimaryDNS           string   `xml:"PrimaryDNS,omitempty"`
		SecondaryDNS         string   `xml:"SecondaryDNS,omitempty"`
	}

	// AddressInfo is one decoded CurrentAddressInfo entry.
	AddressInfo struct {
		Address string       `json:"address"`
		Type    AddressType  `json:"type"`
		State   AddressState `json:"state"`
	}

	PullResponse struct {
		XMLName               xml.Name           `xml:"PullResponse"`
		IPv6PortSettingsItems []IPv6PortSettings `xml:"Items>IPS_IPv6PortSettings"`
	}
)

// AddressType describes how an IPv6 address in CurrentAddressInfo was obtained.
//
// 0 Link local, 1 Router advertised, 2 DHCPv6, 3 Static, 4 Not owned by firmware.
type AddressType int

// AddressState is the IPv6 address state reported in CurrentAddressInfo.
//
// 0 DAD in progress, 1 Valid, 2 Deprecated, 3 Preferred or deprecated (covers both
// the preferred and deprecated states), 4 Expired, 5 Duplicate, 6 Not owned by firmware.
type AddressState int
