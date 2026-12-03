/*********************************************************************
 * Copyright (c) Intel Corporation 2026
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package elementsettingdata

import (
	"encoding/xml"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/go-wsman-messages/v2/internal/message"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/cim/models"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/common"
	"github.com/device-management-toolkit/go-wsman-messages/v2/pkg/wsman/wsmantesting"
)

const (
	testAnonymousAddress = "http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous"
	addressingSpace      = "http://schemas.xmlsoap.org/ws/2004/08/addressing"
	wsmanSpace           = "http://schemas.dmtf.org/wbem/wsman/1/wsman.xsd"
	enumerationSpace     = "http://schemas.xmlsoap.org/ws/2004/09/enumeration"
	ethernetPortURI      = "http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_EthernetPort"
	ipv6PortSettingURI   = "http://intel.com/wbem/wscim/1/ips-schema/1/IPS_IPv6PortSettings"
	wiredPortDeviceID    = "Intel(r) AMT Ethernet Port 0"
	wiredIPv6Instance    = "Intel(r) IPS IPv6 Settings 0"

	// wiredEPRSelectors is the header SelectorSet sent verbatim in the Get (04)
	// and the accepted Put (07) recorded against AMT 18.1.18.
	wiredEPRSelectors = `<w:SelectorSet><w:Selector Name="ManagedElement"><a:EndpointReference><a:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:Address><a:ReferenceParameters><w:ResourceURI>http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_EthernetPort</w:ResourceURI><w:SelectorSet><w:Selector Name="CreationClassName">CIM_EthernetPort</w:Selector><w:Selector Name="DeviceID">Intel(r) AMT Ethernet Port 0</w:Selector><w:Selector Name="SystemCreationClassName">CIM_ComputerSystem</w:Selector><w:Selector Name="SystemName">Intel(r) AMT</w:Selector></w:SelectorSet></a:ReferenceParameters></a:EndpointReference></w:Selector><w:Selector Name="SettingData"><a:EndpointReference><a:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:Address><a:ReferenceParameters><w:ResourceURI>http://intel.com/wbem/wscim/1/ips-schema/1/IPS_IPv6PortSettings</w:ResourceURI><w:SelectorSet><w:Selector Name="InstanceID">Intel(r) IPS IPv6 Settings 0</w:Selector></w:SelectorSet></a:ReferenceParameters></a:EndpointReference></w:Selector></w:SelectorSet>`

	// acceptedPutBody is the Body content of the Put AMT 18.1.18 accepted (07).
	acceptedPutBody = `<h:CIM_ElementSettingData xmlns:h="http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_ElementSettingData"><h:IsCurrent>2</h:IsCurrent><h:ManagedElement><a:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:Address><a:ReferenceParameters><w:ResourceURI>http://schemas.dmtf.org/wbem/wscim/1/cim-schema/2/CIM_EthernetPort</w:ResourceURI><w:SelectorSet><w:Selector Name="CreationClassName">CIM_EthernetPort</w:Selector><w:Selector Name="DeviceID">Intel(r) AMT Ethernet Port 0</w:Selector><w:Selector Name="SystemCreationClassName">CIM_ComputerSystem</w:Selector><w:Selector Name="SystemName">Intel(r) AMT</w:Selector></w:SelectorSet></a:ReferenceParameters></h:ManagedElement><h:SettingData><a:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:Address><a:ReferenceParameters><w:ResourceURI>http://intel.com/wbem/wscim/1/ips-schema/1/IPS_IPv6PortSettings</w:ResourceURI><w:SelectorSet><w:Selector Name="InstanceID">Intel(r) IPS IPv6 Settings 0</w:Selector></w:SelectorSet></a:ReferenceParameters></h:SettingData></h:CIM_ElementSettingData>`
)

// decodedRef builds an AssociationReference the way encoding/xml decodes one
// from an AMT response (namespaced XMLNames populated).
func decodedRef(resourceURI string, selectors ...[2]string) models.AssociationReference {
	ref := models.AssociationReference{
		Address: testAnonymousAddress,
		ReferenceParameters: models.ReferenceParametersNoNamespace{
			XMLName:     xml.Name{Space: addressingSpace, Local: "ReferenceParameters"},
			ResourceURI: resourceURI,
			SelectorSet: models.SelectorNoNamespace{
				XMLName: xml.Name{Space: wsmanSpace, Local: "SelectorSet"},
			},
		},
	}

	for _, s := range selectors {
		ref.ReferenceParameters.SelectorSet.Selectors = append(ref.ReferenceParameters.SelectorSet.Selectors, models.SelectorResponse{
			XMLName: xml.Name{Space: wsmanSpace, Local: "Selector"},
			Name:    s[0],
			Text:    s[1],
		})
	}

	return ref
}

// plainRef builds an AssociationReference the way a caller would by hand.
func plainRef(resourceURI string, selectors ...[2]string) models.AssociationReference {
	ref := models.AssociationReference{
		Address: testAnonymousAddress,
		ReferenceParameters: models.ReferenceParametersNoNamespace{
			ResourceURI: resourceURI,
		},
	}

	for _, s := range selectors {
		ref.ReferenceParameters.SelectorSet.Selectors = append(ref.ReferenceParameters.SelectorSet.Selectors, models.SelectorResponse{Name: s[0], Text: s[1]})
	}

	return ref
}

func wiredPortSelectors() [][2]string {
	return [][2]string{
		{"CreationClassName", "CIM_EthernetPort"},
		{"DeviceID", wiredPortDeviceID},
		{"SystemCreationClassName", "CIM_ComputerSystem"},
		{"SystemName", "Intel(r) AMT"},
	}
}

func decodedWiredIPv6(isCurrent IsCurrent) ElementSettingData {
	return ElementSettingData{
		IsCurrent:      isCurrent,
		ManagedElement: decodedRef(ethernetPortURI, wiredPortSelectors()...),
		SettingData:    decodedRef(ipv6PortSettingURI, [2]string{"InstanceID", wiredIPv6Instance}),
	}
}

func TestJSONAndYAML(t *testing.T) {
	t.Parallel()

	response := Response{Body: Body{GetResponse: ElementSettingData{IsCurrent: IsCurrentCurrent}}}

	assert.Contains(t, response.JSON(), `"IsCurrent":1`)
	assert.Contains(t, response.YAML(), "iscurrent: 1")
}

func TestPositiveCIM_ElementSettingData(t *testing.T) {
	t.Parallel()

	messageID := 0
	resourceURIBase := wsmantesting.CIMResourceURIBase
	wsmanMessageCreator := message.NewWSManMessageCreator(resourceURIBase)
	client := wsmantesting.MockClient{
		PackageUnderTest: "cim/elementsettingdata",
	}
	elementUnderTest := NewElementSettingDataWithClient(wsmanMessageCreator, &client)

	wiredME := plainRef(ethernetPortURI, wiredPortSelectors()...)
	wiredSD := plainRef(ipv6PortSettingURI, [2]string{"InstanceID", wiredIPv6Instance})

	tests := []struct {
		name         string
		action       string
		extraHeader  string
		body         string
		responseFunc func() (Response, error)
		check        func(t *testing.T, body Body)
	}{
		{
			"should create and parse a valid CIM_ElementSettingData Enumerate call",
			wsmantesting.Enumerate,
			"",
			wsmantesting.EnumerateBody,
			func() (Response, error) {
				client.CurrentMessage = wsmantesting.CurrentMessageEnumerate

				return elementUnderTest.Enumerate()
			},
			func(t *testing.T, body Body) {
				t.Helper()
				assert.Equal(t, common.EnumerateResponse{EnumerationContext: "7F080000-0000-0000-0000-000000000000"}, body.EnumerateResponse)
			},
		},
		{
			"should create and parse a valid CIM_ElementSettingData Pull call",
			wsmantesting.Pull,
			"",
			wsmantesting.PullBody,
			func() (Response, error) {
				client.CurrentMessage = wsmantesting.CurrentMessagePull

				return elementUnderTest.Pull(wsmantesting.EnumerationContext)
			},
			func(t *testing.T, body Body) {
				t.Helper()
				require.Len(t, body.PullResponse.Items, 5)
				assert.Equal(t, decodedWiredIPv6(IsCurrentNotCurrent), body.PullResponse.Items[2])
				assert.Equal(t, xml.Name{Space: enumerationSpace, Local: "EndOfSequence"}, body.PullResponse.EndOfSequence)
				assert.Empty(t, body.PullResponse.EnumerationContext)
			},
		},
		{
			"should create and parse a valid CIM_ElementSettingData Get call by both endpoint references",
			wsmantesting.Get,
			wiredEPRSelectors,
			"",
			func() (Response, error) {
				client.CurrentMessage = wsmantesting.CurrentMessageGet

				return elementUnderTest.Get(wiredME, wiredSD)
			},
			func(t *testing.T, body Body) {
				t.Helper()
				assert.Equal(t, decodedWiredIPv6(IsCurrentNotCurrent), body.GetResponse)
			},
		},
		{
			"should create the accepted CIM_ElementSettingData Put (IsCurrent plus both refs) and parse the response",
			wsmantesting.Put,
			wiredEPRSelectors,
			acceptedPutBody,
			func() (Response, error) {
				client.CurrentMessage = wsmantesting.CurrentMessagePut

				// IsDefault/IsNext are ignored: AMT only accepted IsCurrent + refs.
				return elementUnderTest.Put(ElementSettingData{
					ManagedElement: wiredME,
					SettingData:    wiredSD,
					IsDefault:      1,
					IsCurrent:      IsCurrentNotCurrent,
					IsNext:         1,
				})
			},
			func(t *testing.T, body Body) {
				t.Helper()
				assert.Equal(t, decodedWiredIPv6(IsCurrentNotCurrent), body.GetResponse)
			},
		},
		{
			"should build a Put from a decoded Pull item byte-identically to a hand-built one",
			wsmantesting.Put,
			wiredEPRSelectors,
			acceptedPutBody,
			func() (Response, error) {
				client.CurrentMessage = wsmantesting.CurrentMessagePut

				return elementUnderTest.Put(decodedWiredIPv6(IsCurrentNotCurrent))
			},
			func(t *testing.T, body Body) {
				t.Helper()
				assert.Equal(t, IsCurrentNotCurrent, body.GetResponse.IsCurrent)
			},
		},
	}

	for _, test := range tests {
		expectedXMLInput := wsmantesting.ExpectedResponse(messageID, resourceURIBase, CIMElementSettingData, test.action, test.extraHeader, test.body)
		messageID++

		response, err := test.responseFunc()
		require.NoError(t, err, test.name)
		assert.Equal(t, expectedXMLInput, response.XMLInput, test.name)
		test.check(t, response.Body)
	}
}

func TestPullPagingExposesEndOfSequence(t *testing.T) {
	t.Parallel()

	wsmanMessageCreator := message.NewWSManMessageCreator(wsmantesting.CIMResourceURIBase)
	client := wsmantesting.MockClient{PackageUnderTest: "cim/elementsettingdata"}
	elementUnderTest := NewElementSettingDataWithClient(wsmanMessageCreator, &client)

	client.CurrentMessage = "pull-page1"
	page1, err := elementUnderTest.Pull(wsmantesting.EnumerationContext)
	require.NoError(t, err)
	assert.Len(t, page1.Body.PullResponse.Items, 17)
	assert.Equal(t, "7F080000-0000-0000-0000-000000000000", page1.Body.PullResponse.EnumerationContext)
	assert.Empty(t, page1.Body.PullResponse.EndOfSequence.Local)
	assert.Equal(t, decodedWiredIPv6(IsCurrentNotCurrent), page1.Body.PullResponse.Items[2])

	client.CurrentMessage = "pull-page2"
	page2, err := elementUnderTest.Pull(page1.Body.PullResponse.EnumerationContext)
	require.NoError(t, err)
	assert.Len(t, page2.Body.PullResponse.Items, 16)
	assert.Equal(t, "EndOfSequence", page2.Body.PullResponse.EndOfSequence.Local)
}

func TestNegativeCIM_ElementSettingData(t *testing.T) {
	t.Parallel()

	wsmanMessageCreator := message.NewWSManMessageCreator(wsmantesting.CIMResourceURIBase)
	client := wsmantesting.MockClient{PackageUnderTest: "cim/elementsettingdata"}
	elementUnderTest := NewElementSettingDataWithClient(wsmanMessageCreator, &client)
	ref := plainRef(ethernetPortURI, wiredPortSelectors()...)

	// "error" makes the mock return an empty body, which fails to unmarshal.
	client.CurrentMessage = wsmantesting.CurrentMessageError

	_, err := elementUnderTest.Enumerate()
	assert.Error(t, err)

	_, err = elementUnderTest.Pull(wsmantesting.EnumerationContext)
	assert.Error(t, err)

	_, err = elementUnderTest.Get(ref, ref)
	assert.Error(t, err)

	_, err = elementUnderTest.Put(ElementSettingData{ManagedElement: ref, SettingData: ref})
	assert.Error(t, err)

	// A missing fixture makes the transport itself fail.
	client.CurrentMessage = "missing"

	_, err = elementUnderTest.Get(ref, ref)
	assert.Error(t, err)

	_, err = elementUnderTest.Put(ElementSettingData{ManagedElement: ref, SettingData: ref})
	assert.Error(t, err)
}

func TestEndpointReferenceSelectorEscapesAndDefaultsAddress(t *testing.T) {
	t.Parallel()

	ref := models.AssociationReference{
		ReferenceParameters: models.ReferenceParametersNoNamespace{
			ResourceURI: "http://example.com/a?b=1&c=2",
			SelectorSet: models.SelectorNoNamespace{
				Selectors: []models.SelectorResponse{{Name: "InstanceID", Text: `<x & "y">`}},
			},
		},
	}

	selector := endpointReferenceSelector("SettingData", ref)

	assert.Equal(t, "SettingData", selector.Name)
	assert.Equal(t, `<a:EndpointReference><a:Address>http://schemas.xmlsoap.org/ws/2004/08/addressing/role/anonymous</a:Address><a:ReferenceParameters><w:ResourceURI>http://example.com/a?b=1&amp;c=2</w:ResourceURI><w:SelectorSet><w:Selector Name="InstanceID">&lt;x &amp; &#34;y&#34;&gt;</w:Selector></w:SelectorSet></a:ReferenceParameters></a:EndpointReference>`, selector.Value)
}
