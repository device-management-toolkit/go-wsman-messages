/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

// Package elementsettingdata facilitates communication with Intel® AMT devices to access the CIM_ElementSettingData association.
//
// CIM_ElementSettingData represents the association between ManagedElements and applicable setting data. On AMT its IsCurrent
// property on the wired CIM_EthernetPort -> IPS_IPv6PortSettings instance turns IPv6 on (1) or off (2) for that port.
//
// Instances have no InstanceID: they are addressed by two endpoint-reference selectors, ManagedElement and SettingData.
package elementsettingdata

import (
	"encoding/xml"
	"fmt"

	"github.com/device-management-toolkit/go-wsman-messages/v2/internal/message"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/base"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/models"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/client"
)

const (
	selectorManagedElement = "ManagedElement"
	selectorSettingData    = "SettingData"
	// anonymousAddress is used when a reference carries no Address; AMT returns it on every reference.
	anonymousAddress = "http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous"
)

type Service struct {
	base.WSManService[Response]
}

// NewElementSettingDataWithClient returns a new instance of the ElementSettingData Service.
func NewElementSettingDataWithClient(wsmanMessageCreator *message.WSManMessageCreator, client client.WSMan) Service {
	return Service{
		base.NewService[Response](wsmanMessageCreator, CIMElementSettingData, client),
	}
}

// Get retrieves the instance that associates managedElement with settingData.
func (s Service) Get(managedElement, settingData models.AssociationReference) (response Response, err error) {
	selectors := associationSelectors(managedElement, settingData)
	header := s.Base.WSManMessageCreator.CreateHeader(message.BaseActionsGet, s.Base.ClassName, selectors, "", "")
	response = Response{
		Message: &client.Message{
			XMLInput: s.Base.WSManMessageCreator.CreateXML(header, message.GetBody),
		},
	}

	return s.execute(response)
}

// Put changes IsCurrent on the instance identified by item.ManagedElement and item.SettingData.
// The body carries IsCurrent and both references, which is the only shape AMT accepts; IsDefault
// and IsNext are not sent.
func (s Service) Put(item ElementSettingData) (response Response, err error) {
	selectors := associationSelectors(item.ManagedElement, item.SettingData)
	request := putRequest{
		H:              fmt.Sprintf("%s%s", message.CIMSchema, CIMElementSettingData),
		IsCurrent:      item.IsCurrent,
		ManagedElement: toEndpointReferenceRef(item.ManagedElement),
		SettingData:    toEndpointReferenceRef(item.SettingData),
	}

	response = Response{
		Message: &client.Message{
			XMLInput: s.Base.Put(&request, true, selectors),
		},
	}

	return s.execute(response)
}

func (s Service) execute(response Response) (Response, error) {
	if err := s.Base.Execute(response.Message); err != nil {
		return response, err
	}

	if err := xml.Unmarshal([]byte(response.XMLOutput), &response); err != nil {
		return response, err
	}

	return response, nil
}

// associationSelectors returns the header selectors in the order AMT accepted: ManagedElement, then SettingData.
func associationSelectors(managedElement, settingData models.AssociationReference) []message.Selector {
	return []message.Selector{
		endpointReferenceSelector(selectorManagedElement, managedElement),
		endpointReferenceSelector(selectorSettingData, settingData),
	}
}

// endpointReferenceSelector builds a header selector whose value is the reference as an
// <a:EndpointReference>. The header builder inserts Value raw, so the text is XML-escaped here.
func endpointReferenceSelector(name string, ref models.AssociationReference) message.Selector {
	// Marshal cannot fail here: the type holds only strings and slices of string-only structs.
	value, _ := xml.Marshal(endpointReference{endpointReferenceRef: toEndpointReferenceRef(ref)})

	return message.Selector{Name: name, Value: string(value)}
}

func toEndpointReferenceRef(ref models.AssociationReference) endpointReferenceRef {
	address := ref.Address
	if address == "" {
		address = anonymousAddress
	}

	out := endpointReferenceRef{
		Address: address,
		ReferenceParameters: referenceParametersRequest{
			ResourceURI: ref.ReferenceParameters.ResourceURI,
		},
	}

	for _, selector := range ref.ReferenceParameters.SelectorSet.Selectors {
		out.ReferenceParameters.SelectorSet.Selectors = append(out.ReferenceParameters.SelectorSet.Selectors, selectorRequest{
			Name: selector.Name,
			Text: selector.Text,
		})
	}

	return out
}
