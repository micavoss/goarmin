// Copyright (c) 2026 Mica Voss
// Use of this source code is governed by an ISC
// license that can be found in the LICENSE file.

package smart

import (
	"net/url"
	"sort"
	"strconv"

	"google.golang.org/protobuf/encoding/protowire"
)

// HTTPRequest describes a web request the watch makes through the ConnectIQHTTP service
// (docs/protocol/04 §5), for the log: which message it is, the method, and the URL's host and
// path. The query values are left out on purpose: weather requests, for one, carry the
// watch's position there. Only the names of the query parameters are kept.
type HTTPRequest struct {
	Kind      string   // the ConnectIQHTTPService field name, e.g. "raw_resource_request"
	Method    string   // "GET", "POST", ... or "" when the message carries none
	Host      string   // "" when the message carries no URL goarmin can read
	Path      string   // the URL path, without the query
	QueryKeys []string // the query parameter names, sorted, without their values
	DataXfer  bool     // RawResourceRequest.use_data_xfer: the watch wants a large body by data transfer
	NoNetwork bool     // goarmin answers it with "no network" (HTTPNoNetworkReply); otherwise it is only acknowledged
}

// ConnectIQHTTPService request fields and their names, from gdi_http.proto.
var httpRequestKinds = map[protowire.Number]string{
	httpConnectIQRequest:   "connect_iq_http_request",
	httpImageRequest:       "connect_iq_image_request",
	httpRawResourceRequest: "raw_resource_request",
	7:                      "connect_iq_oauth_request",
	9:                      "connect_iq_oauth_complete_request",
	11:                     "open_webpage_notification",
}

// RawResourceRequest.method, from gdi_http.proto.
var rawMethods = map[uint64]string{0: "", 1: "GET", 2: "PUT", 3: "POST", 4: "DELETE", 5: "PATCH", 6: "HEAD"}

// ParseHTTPRequest describes the web request in env, and returns false if env is not a
// ConnectIQHTTP-service request. A request whose URL field cannot be read still returns its
// kind, so every request the watch makes shows up in the log.
func ParseHTTPRequest(env Envelope) (HTTPRequest, bool) {
	if env.Service != ServiceConnectIQHTTP {
		return HTTPRequest{}, false
	}
	var r HTTPRequest
	var body []byte
	err := walk("ConnectIQHTTPService", env.Payload, nil, func(f *field) (bool, error) {
		if r.Kind != "" || f.typ != protowire.BytesType {
			return true, nil
		}
		if k, ok := httpRequestKinds[f.num]; ok {
			r.Kind, body = k, f.data
			r.NoNetwork = f.num == httpConnectIQRequest || f.num == httpImageRequest || f.num == httpRawResourceRequest
		}
		return true, nil
	})
	if err != nil || r.Kind == "" {
		return HTTPRequest{}, false
	}
	var rawURL string
	_ = walk(r.Kind, body, nil, func(f *field) (bool, error) {
		switch {
		case f.num == 1 && f.typ == protowire.BytesType && rawURL == "":
			rawURL = string(f.data)
		case f.num == 2 && f.typ == protowire.VarintType && r.Kind == "connect_iq_http_request":
			r.Method = "http_method " + strconv.FormatUint(f.u, 10) // enum values not mapped yet
		case f.num == 3 && f.typ == protowire.VarintType && r.Kind == "raw_resource_request":
			if m, ok := rawMethods[f.u]; ok {
				r.Method = m
			} else {
				r.Method = "method " + strconv.FormatUint(f.u, 10)
			}
		case f.num == 6 && f.typ == protowire.VarintType && r.Kind == "raw_resource_request":
			r.DataXfer = f.u != 0
		}
		return true, nil
	})
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		r.Host, r.Path = u.Host, u.Path
		for k := range u.Query() {
			r.QueryKeys = append(r.QueryKeys, k)
		}
		sort.Strings(r.QueryKeys)
	}
	return r, true
}
