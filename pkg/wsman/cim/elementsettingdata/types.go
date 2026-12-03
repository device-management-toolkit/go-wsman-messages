/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package elementsettingdata

import (
	"encoding/xml"

	"github.com/device-management-toolkit/go-wsman-messages/v2/internal/message"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/models"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/common"
)

// Response Types.
type (
	Response struct {
		*client.Message
		XMLName xml.Name       `xml:"Envelope"`
		Header  message.Header `xml:"Header"`
		Body    Body           `xml:"Body"`
	}

	// Body holds a single instance for Get and Put (AMT echoes the instance in
	// PutResponse), an EnumerationContext for Enumerate, or a page of items for Pull.
	Body struct {
		XMLName           xml.Name           `xml:"Body"`
		GetResponse       ElementSettingData `xml:"CIM_ElementSettingData"`
		PullResponse      PullResponse
		EnumerateResponse common.EnumerateResponse
	}

	// PullResponse is one page of a Pull. AMT pages this class even with a large
	// MaxElements (33 items came back as 17 + 16 on AMT 18.1.18), so callers that
	// need every item must keep calling Pull with EnumerationContext until
	// EndOfSequence is set (EndOfSequence.Local != "").
	PullResponse struct {
		XMLName xml.Name `xml:"PullResponse"`
		common.EnumerateResponse
		Items         []ElementSettingData `xml:"Items>CIM_ElementSettingData"`
		EndOfSequence xml.Name             `xml:"EndOfSequence"`
	}

	// ElementSettingData associates a ManagedElement with one of its SettingData
	// objects. AMT returns the fields in the order IsCurrent, IsDefault, IsNext,
	// ManagedElement, SettingData.
	ElementSettingData struct {
		ManagedElement models.AssociationReference `xml:"ManagedElement"` // The ManagedElement.
		SettingData    models.AssociationReference `xml:"SettingData"`    // The SettingData object that is associated with the ManagedElement.
		IsDefault      int                         `xml:"IsDefault"`      // Indicates whether this is the default setting data (0 Unknown, 1 Is Default, 2 Is Not Default).
		IsCurrent      IsCurrent                   `xml:"IsCurrent"`      // Indicates whether this is the current setting data (0 Unknown, 1 Is Current, 2 Is Not Current).
		IsNext         int                         `xml:"IsNext"`         // Indicates whether this is the next setting data to be applied (0 Unknown, 1 Is Next, 2 Is Not Next, 3 Is Next For Single Use).
	}

	// IsCurrent indicates whether the SettingData is the current configuration of the ManagedElement.
	IsCurrent int
)

// Request Types. AMT rejects a Put that carries only IsCurrent (SchemaValidationError);
// it accepts IsCurrent followed by both endpoint references, each with Address and
// ReferenceParameters. The a: and w: prefixes are declared on the envelope.
type (
	putRequest struct {
		XMLName        xml.Name             `xml:"h:CIM_ElementSettingData"`
		H              string               `xml:"xmlns:h,attr"`
		IsCurrent      IsCurrent            `xml:"h:IsCurrent"`
		ManagedElement endpointReferenceRef `xml:"h:ManagedElement"`
		SettingData    endpointReferenceRef `xml:"h:SettingData"`
	}

	// endpointReference is the header selector value form of a reference.
	endpointReference struct {
		XMLName xml.Name `xml:"a:EndpointReference"`
		endpointReferenceRef
	}

	endpointReferenceRef struct {
		Address             string                     `xml:"a:Address"`
		ReferenceParameters referenceParametersRequest `xml:"a:ReferenceParameters"`
	}

	referenceParametersRequest struct {
		ResourceURI string             `xml:"w:ResourceURI"`
		SelectorSet selectorSetRequest `xml:"w:SelectorSet"`
	}

	selectorSetRequest struct {
		Selectors []selectorRequest `xml:"w:Selector"`
	}

	selectorRequest struct {
		Name string `xml:"Name,attr"`
		Text string `xml:",chardata"`
	}
)
