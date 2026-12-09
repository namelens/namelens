package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/namelens/namelens/internal/api"
)

const (
	defaultProtocolVersion = "2025-03-26"
	maxMCPBodyBytes        = 64 * 1024
	maxMCPBatchSize        = 20

	rpcErrParseError     = -32700
	rpcErrInvalidRequest = -32600
	rpcErrMethodNotFound = -32601
	rpcErrInvalidParams  = -32602
)

var (
	supportedProtocolVersions = map[string]bool{
		"2025-03-26": true,
		"2024-11-05": true,
	}
	jsonNullID = json.RawMessage("null")
)

// Handler implements a stateless, read-only MCP Streamable HTTP endpoint
// (JSON-RPC 2.0 over POST /mcp) backed by api.Server.
type Handler struct {
	apiServer *api.Server
}

// NewHandler creates a read-only MCP Streamable HTTP handler.
func NewHandler(apiServer *api.Server) *Handler {
	return &Handler{apiServer: apiServer}
}

type parsedRPCRequest struct {
	ID             json.RawMessage
	IsNotification bool
	Method         string
	Params         json.RawMessage
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion,omitempty"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
	IdempotentHint  bool `json:"idempotentHint"`
	OpenWorldHint   bool `json:"openWorldHint"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations toolAnnotations `json:"annotations"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	Content           []toolContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

type checkNameArgs struct {
	Name       string    `json:"name"`
	Profile    *string   `json:"profile,omitempty"`
	TLDs       *[]string `json:"tlds,omitempty"`
	Registries *[]string `json:"registries,omitempty"`
	Handles    *[]string `json:"handles,omitempty"`
	Expert     *bool     `json:"expert,omitempty"`
}

type compareNamesArgs struct {
	Names      []string  `json:"names"`
	Profile    *string   `json:"profile,omitempty"`
	TLDs       *[]string `json:"tlds,omitempty"`
	Registries *[]string `json:"registries,omitempty"`
	Handles    *[]string `json:"handles,omitempty"`
	Expert     *bool     `json:"expert,omitempty"`
}

// ServeHTTP handles MCP Streamable HTTP requests on /mcp.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "only POST is supported on /mcp"},
		})
		return
	}

	// Validate Origin header per MCP 2025-03-26 Streamable HTTP transport spec
	// to prevent DNS rebinding and cross-origin browser abuse.
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isAllowedOrigin(origin) {
		writeJSON(w, http.StatusForbidden, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "untrusted Origin header"},
		})
		return
	}

	// Require application/json Content-Type to block browser simple requests (e.g. text/plain).
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		writeJSON(w, http.StatusUnsupportedMediaType, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "Content-Type must be application/json"},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxMCPBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "request body exceeds maximum size"},
		})
		return
	}

	// Parse a single top-level JSON value (object or batch array) and reject trailing data.
	var topLevel json.RawMessage
	if err := decodeSingleJSON(body, &topLevel, false); err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "invalid JSON-RPC payload"},
		})
		return
	}

	trimmed := bytes.TrimSpace(topLevel)
	if len(trimmed) == 0 {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "empty JSON-RPC payload"},
		})
		return
	}

	if trimmed[0] == '[' {
		h.handleBatch(r.Context(), w, trimmed)
		return
	}

	if trimmed[0] != '{' {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "JSON-RPC payload must be an object or batch array"},
		})
		return
	}

	resp, isNotif, status := h.processSingleMessage(r.Context(), trimmed)
	if isNotif {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, status, resp)
}

func (h *Handler) handleBatch(ctx context.Context, w http.ResponseWriter, raw []byte) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "invalid JSON-RPC batch"},
		})
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "JSON-RPC batch must not be empty"},
		})
		return
	}
	if len(items) > maxMCPBatchSize {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: fmt.Sprintf("JSON-RPC batch exceeds maximum size of %d", maxMCPBatchSize)},
		})
		return
	}

	responses := make([]jsonRPCResponse, 0, len(items))
	for _, item := range items {
		resp, isNotif, _ := h.processSingleMessage(ctx, item)
		if !isNotif {
			responses = append(responses, resp)
		}
	}
	if len(responses) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, responses)
}

func (h *Handler) processSingleMessage(ctx context.Context, raw []byte) (jsonRPCResponse, bool, int) {
	req, rpcErr := parseRPCEnvelope(raw)
	if rpcErr != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      jsonNullID,
			Error:   rpcErr,
		}, false, http.StatusBadRequest
	}
	if req.IsNotification {
		return jsonRPCResponse{}, true, http.StatusAccepted
	}

	switch req.Method {
	case "initialize":
		return h.handleInitialize(req), false, http.StatusOK
	case "ping":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, false, http.StatusOK
	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": readOnlyTools(),
			},
		}, false, http.StatusOK
	case "tools/call":
		return h.handleToolCall(ctx, req), false, http.StatusOK
	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrMethodNotFound, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, false, http.StatusOK
	}
}

func parseRPCEnvelope(raw []byte) (parsedRPCRequest, *jsonRPCError) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return parsedRPCRequest{}, &jsonRPCError{Code: rpcErrInvalidRequest, Message: "JSON-RPC message must be a JSON object"}
	}

	var version string
	rawVer, ok := fields["jsonrpc"]
	if !ok || json.Unmarshal(rawVer, &version) != nil || version != "2.0" {
		return parsedRPCRequest{}, &jsonRPCError{Code: rpcErrInvalidRequest, Message: "jsonrpc must be '2.0'"}
	}

	var method string
	rawMethod, ok := fields["method"]
	if !ok || json.Unmarshal(rawMethod, &method) != nil || strings.TrimSpace(method) == "" {
		return parsedRPCRequest{}, &jsonRPCError{Code: rpcErrInvalidRequest, Message: "method must be a non-empty string"}
	}

	req := parsedRPCRequest{
		Method: method,
	}
	if rawParams, hasParams := fields["params"]; hasParams {
		trimmedParams := bytes.TrimSpace(rawParams)
		if len(trimmedParams) == 0 || (trimmedParams[0] != '{' && trimmedParams[0] != '[') {
			return parsedRPCRequest{}, &jsonRPCError{Code: rpcErrInvalidRequest, Message: "params must be a JSON object or array"}
		}
		req.Params = rawParams
	}

	rawID, hasID := fields["id"]
	if !hasID {
		req.IsNotification = true
		return req, nil
	}

	if !isValidRequestID(rawID) {
		return parsedRPCRequest{}, &jsonRPCError{Code: rpcErrInvalidRequest, Message: "id must be a string or number"}
	}
	req.ID = rawID
	return req, nil
}

// isValidRequestID enforces MCP 2025-03-26 JSON-RPC ID rules:
// id MUST be a JSON string or JSON number (never null, object, array, or boolean).
func isValidRequestID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '"' {
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		// Ensure the raw token wasn't a quoted string or null/bool
		if trimmed[0] == '-' || (trimmed[0] >= '0' && trimmed[0] <= '9') {
			return true
		}
	}
	return false
}

func isAllowedOrigin(rawOrigin string) bool {
	u, err := url.Parse(rawOrigin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func isJSONContentType(header string) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(header)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

func (h *Handler) handleInitialize(req parsedRPCRequest) jsonRPCResponse {
	protocolVersion := defaultProtocolVersion
	if len(bytes.TrimSpace(req.Params)) > 0 && !bytes.Equal(bytes.TrimSpace(req.Params), []byte("null")) {
		var params initializeParams
		if err := decodeSingleJSON(req.Params, &params, false); err != nil {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid initialize params"},
			}
		}
		if supportedProtocolVersions[params.ProtocolVersion] {
			protocolVersion = params.ProtocolVersion
		}
	}

	version := "dev"
	if h.apiServer != nil && h.apiServer.Version() != "" {
		version = h.apiServer.Version()
	}

	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result: map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{
					"listChanged": false,
				},
			},
			"serverInfo": map[string]any{
				"name":    "namelens",
				"version": version,
			},
		},
	}
}

func (h *Handler) handleToolCall(ctx context.Context, req parsedRPCRequest) jsonRPCResponse {
	var params toolCallParams
	if err := decodeSingleJSON(req.Params, &params, false); err != nil || strings.TrimSpace(params.Name) == "" {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "tools/call requires params.name"},
		}
	}

	if h.apiServer == nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  toolErrorResult("control plane API server is not initialized"),
		}
	}

	switch params.Name {
	case "check_name":
		return h.callCheckName(ctx, req.ID, params.Arguments)
	case "compare_names":
		return h.callCompareNames(ctx, req.ID, params.Arguments)
	case "list_profiles":
		return h.callListProfiles(req.ID, params.Arguments)
	case "get_status":
		return h.callGetStatus(req.ID, params.Arguments)
	default:
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: fmt.Sprintf("unknown tool: %s", params.Name)},
		}
	}
}

func (h *Handler) callCheckName(ctx context.Context, id json.RawMessage, rawArgs json.RawMessage) jsonRPCResponse {
	var args checkNameArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid check_name arguments: " + err.Error()},
		}
	}

	apiReq := api.CheckRequest{
		Name:   args.Name,
		Expert: args.Expert,
		Tlds:   args.TLDs,
	}
	if args.Profile != nil {
		p := api.CheckRequestProfile(*args.Profile)
		apiReq.Profile = &p
	}
	if args.Registries != nil {
		regs := make([]api.CheckRequestRegistries, len(*args.Registries))
		for i, r := range *args.Registries {
			regs[i] = api.CheckRequestRegistries(r)
		}
		apiReq.Registries = &regs
	}
	if args.Handles != nil {
		hdls := make([]api.CheckRequestHandles, len(*args.Handles))
		for i, hdl := range *args.Handles {
			hdls[i] = api.CheckRequestHandles(hdl)
		}
		apiReq.Handles = &hdls
	}

	resp, err := h.apiServer.CheckNameData(ctx, apiReq)
	if err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult(err.Error()),
		}
	}

	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	}
}

func (h *Handler) callCompareNames(ctx context.Context, id json.RawMessage, rawArgs json.RawMessage) jsonRPCResponse {
	var args compareNamesArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid compare_names arguments: " + err.Error()},
		}
	}

	apiReq := api.CompareRequest{
		Names:  args.Names,
		Expert: args.Expert,
		Tlds:   args.TLDs,
	}
	if args.Profile != nil {
		p := api.CompareRequestProfile(*args.Profile)
		apiReq.Profile = &p
	}
	if args.Registries != nil {
		regs := make([]api.CompareRequestRegistries, len(*args.Registries))
		for i, r := range *args.Registries {
			regs[i] = api.CompareRequestRegistries(r)
		}
		apiReq.Registries = &regs
	}
	if args.Handles != nil {
		hdls := make([]api.CompareRequestHandles, len(*args.Handles))
		for i, hdl := range *args.Handles {
			hdls[i] = api.CompareRequestHandles(hdl)
		}
		apiReq.Handles = &hdls
	}

	resp, err := h.apiServer.CompareCandidatesData(ctx, apiReq)
	if err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult(err.Error()),
		}
	}

	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	}
}

func (h *Handler) callListProfiles(id json.RawMessage, rawArgs json.RawMessage) jsonRPCResponse {
	var empty struct{}
	if err := decodeOptionalEmptyArgs(rawArgs, &empty); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid list_profiles arguments: " + err.Error()},
		}
	}

	resp := h.apiServer.ListProfilesData()
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	}
}

func (h *Handler) callGetStatus(id json.RawMessage, rawArgs json.RawMessage) jsonRPCResponse {
	var empty struct{}
	if err := decodeOptionalEmptyArgs(rawArgs, &empty); err != nil {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid get_status arguments: " + err.Error()},
		}
	}

	status := h.apiServer.StatusData()
	payload := map[string]any{
		"version":            h.apiServer.Version(),
		"inference_disabled": h.apiServer.IsInferenceDisabled(),
		"providers":          status.Providers,
	}
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(payload),
	}
}

func readOnlyTools() []toolDefinition {
	roExternal := toolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   true,
	}
	roLocal := toolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
	return []toolDefinition{
		{
			Name:        "check_name",
			Description: "Read-only availability check for a single candidate name across domains, package registries, and social handles.",
			Annotations: roExternal,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"name"},
				"properties": map[string]any{
					"name":       map[string]any{"type": "string", "minLength": 1, "maxLength": 63, "description": "Candidate name to check"},
					"profile":    map[string]any{"type": "string", "description": "Built-in profile name (e.g. minimal, developer, startup, comprehensive)"},
					"tlds":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional TLD list override (pass [] to suppress domain checks)"},
					"registries": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional package registry list override (pass [] to suppress registry checks)"},
					"handles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional social handle list override (pass [] to suppress handle checks)"},
					"expert":     map[string]any{"type": "boolean", "description": "Request AI expert analysis (subject to server inference circuit breaker)"},
				},
			},
		},
		{
			Name:        "compare_names",
			Description: "Read-only comparison of 2 to 10 candidate names across the same check profile.",
			Annotations: roExternal,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"names"},
				"properties": map[string]any{
					"names":      map[string]any{"type": "array", "minItems": 2, "maxItems": 10, "items": map[string]any{"type": "string"}, "description": "2 to 10 candidate names to compare"},
					"profile":    map[string]any{"type": "string", "description": "Built-in profile name"},
					"tlds":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"registries": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"handles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"expert":     map[string]any{"type": "boolean", "description": "Request AI expert analysis (subject to server inference circuit breaker)"},
				},
			},
		},
		{
			Name:        "list_profiles",
			Description: "List all built-in NameLens check profiles and their default TLDs, registries, and handles.",
			Annotations: roLocal,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{},
			},
		},
		{
			Name:        "get_status",
			Description: "Return server version, configured availability checker providers, and inference circuit breaker state.",
			Annotations: roLocal,
			InputSchema: map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"properties":           map[string]any{},
			},
		},
	}
}

func decodeSingleJSON(data []byte, dst any, disallowUnknown bool) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errors.New("arguments object is required")
	}
	return decodeSingleJSON(trimmed, dst, true)
}

func decodeOptionalEmptyArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return decodeSingleJSON(trimmed, dst, true)
}

func toolSuccessResult(payload any) callToolResult {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return toolErrorResult("failed to serialize tool response: " + err.Error())
	}
	return callToolResult{
		Content:           []toolContent{{Type: "text", Text: string(encoded)}},
		StructuredContent: payload,
	}
}

func toolErrorResult(msg string) callToolResult {
	return callToolResult{
		Content: []toolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
