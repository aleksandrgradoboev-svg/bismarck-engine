package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// Wire rules of the stateless MCP revision (2026-07-28): request metadata,
// result types, and the server/discover result (pi protocol/stateless.ts).

// CodeHeaderMismatch is the error code of a request whose Mcp-* headers do not
// match its body (MCP 2026-07-28).
const CodeHeaderMismatch = -32020

// statelessErrorCodes are the codes MCP 2026-07-28 reserves: header mismatch,
// missing required client capability, and unsupported protocol version. Only
// servers of that revision send them.
var statelessErrorCodes = []int{CodeHeaderMismatch, -32021, -32022}

const (
	metaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	metaClientInfo         = "io.modelcontextprotocol/clientInfo"
	metaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaLogLevel           = "io.modelcontextprotocol/logLevel"
	metaServerInfo         = "io.modelcontextprotocol/serverInfo"
	metaSubscriptionID     = "io.modelcontextprotocol/subscriptionId"
)

// statelessMeta is what every stateless request declares about the client in
// its _meta (pi StatelessRequestMeta).
func statelessMeta(info Implementation, caps ClientCapabilities, level LoggingLevel) (rawMessage, error) {
	values := map[string]any{
		metaProtocolVersion:    StatelessProtocolVersion,
		metaClientInfo:         info,
		metaClientCapabilities: caps,
	}
	if level != "" {
		values[metaLogLevel] = level
	}
	meta := rawMessage{}
	for key, value := range values {
		data, err := marshalNoEscape(value)
		if err != nil {
			return nil, err
		}
		meta[key] = data
	}
	return meta, nil
}

type statelessResultKind int

const (
	resultComplete statelessResultKind = iota
	resultInputRequired
	// resultExtension is a result type an MCP extension defines
	// (upload_required, say).
	resultExtension
)

// inputRequest is a request the server needs answered before it can complete
// a request (pi InputRequest).
type inputRequest struct {
	key    string
	method string
	params json.RawMessage
}

// statelessResult is a result of a stateless request, by resultType.
type statelessResult struct {
	kind          statelessResultKind
	resultType    string
	inputRequests []inputRequest
	// requestState is raw; empty when the result names none.
	requestState json.RawMessage
}

// readStatelessResult reads the resultType of a stateless result (wire input).
// A result without one is complete; other result types than the base
// protocol's are left to the caller, which knows the extensions it supports.
func readStatelessResult(method string, raw json.RawMessage) (statelessResult, error) {
	var fields rawMessage
	if !isObject(raw) || json.Unmarshal(raw, &fields) != nil {
		return statelessResult{}, invalid("Invalid MCP " + method + " result")
	}
	typ := fields["resultType"]
	if jsonType(typ) == "undefined" {
		return statelessResult{kind: resultComplete}, nil
	}
	resultType, ok := stringValue(typ)
	if !ok {
		return statelessResult{}, unsupportedResultType(method, string(bytes.TrimSpace(typ)))
	}
	switch resultType {
	case "complete":
		return statelessResult{kind: resultComplete, resultType: resultType}, nil
	case "input_required":
	default:
		return statelessResult{kind: resultExtension, resultType: resultType}, nil
	}
	requestsRaw, state := fields["inputRequests"], fields["requestState"]
	requests, ok := readInputRequests(requestsRaw)
	if !ok {
		return statelessResult{}, invalid("Invalid input requests in MCP " + method + " result")
	}
	if t := jsonType(state); t != "undefined" && t != "string" {
		return statelessResult{}, invalid("Invalid request state in MCP " + method + " result")
	}
	if len(requestsRaw) == 0 && len(state) == 0 {
		return statelessResult{}, invalid("MCP " + method + " result requires input but names neither input requests nor request state")
	}
	return statelessResult{kind: resultInputRequired, resultType: resultType, inputRequests: requests, requestState: state}, nil
}

func unsupportedResultType(method, resultType string) error {
	return invalid(fmt.Sprintf("Unsupported MCP %s result type: %s", method, resultType))
}

// readInputRequests reads the input requests in the order the server wrote
// them; absent ones are none.
func readInputRequests(raw json.RawMessage) ([]inputRequest, bool) {
	if len(raw) == 0 {
		return nil, true
	}
	if !isObject(raw) {
		return nil, false
	}
	var requests []inputRequest
	for _, f := range orderedFields(raw) {
		var fields rawMessage
		if !isObject(f.value) || json.Unmarshal(f.value, &fields) != nil {
			return nil, false
		}
		method, ok := stringValue(fields["method"])
		if t := jsonType(fields["params"]); !ok || t != "undefined" && t != "object" {
			return nil, false
		}
		requests = append(requests, inputRequest{key: f.name, method: method, params: fields["params"]})
	}
	return requests, true
}

// discoverResult is the answer to server/discover (pi DiscoverResult), with the
// server's name and version from its _meta: servers should name themselves,
// but need not.
type discoverResult struct {
	SupportedVersions []string           `json:"supportedVersions"`
	Capabilities      ServerCapabilities `json:"capabilities"`
	Instructions      string             `json:"instructions"`
	serverInfo        *Implementation
}

func validateDiscoverResult(raw json.RawMessage) (*discoverResult, error) {
	bad := invalid("Invalid MCP server/discover result")
	var fields rawMessage
	if !isObject(raw) || json.Unmarshal(raw, &fields) != nil ||
		jsonType(fields["supportedVersions"]) != "array" || jsonType(fields["capabilities"]) != "object" {
		return nil, bad
	}
	if t := jsonType(fields["instructions"]); t != "undefined" && t != "string" {
		return nil, bad
	}
	if _, ok := stringArray(fields["supportedVersions"]); !ok {
		return nil, bad
	}
	var res discoverResult
	if json.Unmarshal(raw, &res) != nil {
		return nil, bad
	}
	var meta, info rawMessage
	if isObject(fields["_meta"]) {
		_ = json.Unmarshal(fields["_meta"], &meta)
	}
	if isObject(meta[metaServerInfo]) {
		_ = json.Unmarshal(meta[metaServerInfo], &info)
	}
	name, hasName := stringValue(info["name"])
	version, hasVersion := stringValue(info["version"])
	if hasName && hasVersion {
		title, _ := stringValue(info["title"])
		res.serverInfo = &Implementation{Name: name, Version: version, Title: title}
	}
	return &res, nil
}

// subscriptionIDOf is the subscription a notification belongs to (_meta), by
// the id of its subscriptions/listen request.
func subscriptionIDOf(params json.RawMessage) json.RawMessage {
	var fields struct {
		Meta rawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &fields) != nil {
		return nil
	}
	return fields.Meta[metaSubscriptionID]
}

// readSubscriptionFilter is the notification types a
// notifications/subscriptions/acknowledged agrees to (wire input); others are
// left out.
func readSubscriptionFilter(params json.RawMessage) SubscriptionFilter {
	var fields struct {
		Notifications rawMessage `json:"notifications"`
	}
	if json.Unmarshal(params, &fields) != nil {
		return SubscriptionFilter{}
	}
	n := fields.Notifications
	isTrue := func(key string) bool { return string(bytes.TrimSpace(n[key])) == "true" }
	filter := SubscriptionFilter{
		ToolsListChanged:     isTrue("toolsListChanged"),
		PromptsListChanged:   isTrue("promptsListChanged"),
		ResourcesListChanged: isTrue("resourcesListChanged"),
	}
	filter.ResourceSubscriptions, _ = stringArray(n["resourceSubscriptions"])
	return filter
}

// stringArray decodes a JSON array of strings, and nothing else: encoding/json
// alone would take null for an empty string.
func stringArray(raw json.RawMessage) ([]string, bool) {
	var items []json.RawMessage
	if jsonType(raw) != "array" || json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	if slices.ContainsFunc(items, func(item json.RawMessage) bool { return jsonType(item) != "string" }) {
		return nil, false
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i], _ = stringValue(item)
	}
	return out, true
}
