// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"reflect"
	"testing"
)

func TestParseHTTPRequest(t *testing.T) {
	agps := sfield(1, "https://api.gcs.garmin.com/ephemeris/cpe/sony/lle?coverage=WEEKS_1&constellations=GPS,GALILEO")
	weather := sfield(1, "https://api.gcs.garmin.com/weather/v2/forecast/day?lat=1.5&lon=2.5")
	cases := []struct {
		name    string
		payload []byte // ConnectIQHTTPService payload
		want    HTTPRequest
	}{
		{"raw AGPS request by data transfer", lfield(5, agps, vfield(3, 1), vfield(6, 1)), HTTPRequest{
			Kind: "raw_resource_request", Method: "GET", Host: "api.gcs.garmin.com",
			Path: "/ephemeris/cpe/sony/lle", QueryKeys: []string{"constellations", "coverage"},
			DataXfer: true, NoNetwork: true,
		}},
		{"raw weather request keeps no position", lfield(5, weather, vfield(3, 1)), HTTPRequest{
			Kind: "raw_resource_request", Method: "GET", Host: "api.gcs.garmin.com",
			Path: "/weather/v2/forecast/day", QueryKeys: []string{"lat", "lon"}, NoNetwork: true,
		}},
		{"Connect IQ web request", lfield(1, sfield(1, "https://example.invalid/api"), vfield(2, 1)), HTTPRequest{
			Kind: "connect_iq_http_request", Method: "http_method 1", Host: "example.invalid", Path: "/api", NoNetwork: true,
		}},
		{"OAuth request is only acknowledged", lfield(7, vfield(2, 3)), HTTPRequest{
			Kind: "connect_iq_oauth_request",
		}},
		{"raw request with an unknown method", lfield(5, agps, vfield(3, 9)), HTTPRequest{
			Kind: "raw_resource_request", Method: "method 9", Host: "api.gcs.garmin.com",
			Path: "/ephemeris/cpe/sony/lle", QueryKeys: []string{"constellations", "coverage"}, NoNetwork: true,
		}},
	}
	for _, tc := range cases {
		got, ok := ParseHTTPRequest(Envelope{Service: ServiceConnectIQHTTP, Payload: tc.payload})
		if !ok {
			t.Errorf("%s: not recognised", tc.name)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.name, got, tc.want)
		}
	}

	for _, tc := range []struct {
		name string
		env  Envelope
	}{
		{"a response, not a request", Envelope{Service: ServiceConnectIQHTTP, Payload: lfield(2, vfield(1, 100))}},
		{"malformed", Envelope{Service: ServiceConnectIQHTTP, Payload: []byte{0x0A, 0x05}}},
		{"another service", Envelope{Service: ServiceFileAccess, Payload: lfield(5, agps)}},
	} {
		if r, ok := ParseHTTPRequest(tc.env); ok {
			t.Errorf("%s: recognised as %+v", tc.name, r)
		}
	}
}
