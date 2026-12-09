package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/namelens/namelens/internal/api"
)

const (
	defaultProtocolVersion = "2025-03-26"
	maxMCPBodyBytes        = 64 * 1024

	rpcErrParseError     = -32700
	rpcErrInvalidRequest = -32600
	rpcErrMethodNotFound = -32601
	rpcErrInvalidParams  = -32602
)

var supportedProtocolVersions = map[string]bool{
	"2025-03-26": true,
	"2024-11-05": true,
}

// Handler implements a stateless, read-only MCP Streamable HTTP endpoint
// (JSON-RPC 2.0 over POST /mcp) backed by api.Server.
type Handler struct {
	apiServer *api.Server
}

// NewHandler creates a read-only MCP Streamable HTTP handler.
func NewHandler(apiServer *api.Server) *Handler {
	return &Handler{apiServer: apiServer}
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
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
	Name       string   `json:"name"`
	Profile    *string  `json:"profile,omitempty"`
	TLDs       []string `json:"tlds,omitempty"`
	Registries []string `json:"registries,omitempty"`
	Handles    []string `json:"handles,omitempty"`
	Expert     *bool    `json:"expert,omitempty"`
}

type compareNamesArgs struct {
	Names      []string `json:"names"`
	Profile    *string  `json:"profile,omitempty"`
	TLDs       []string `json:"tlds,omitempty"`
	Registries []string `json:"registries,omitempty"`
	Handles    []string `json:"handles,omitempty"`
	Expert     *bool    `json:"expert,omitempty"`
}

// ServeHTTP handles MCP Streamable HTTP requests on /mcp.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "only POST is supported on /mcp"},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxMCPBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "request body exceeds maximum size"},
		})
		return
	}

	var req jsonRPCRequest
	if err := decodeSingleJSON(body, &req, false); err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: rpcErrParseError, Message: "invalid JSON-RPC request"},
		})
		return
	}

	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrInvalidRequest, Message: "jsonrpc must be '2.0' and method is required"},
		})
		return
	}

	// Notifications (no id) return 202 Accepted with empty body per MCP Streamable HTTP.
	if isNotification(req) {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		h.handleInitialize(w, req)
	case "ping":
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		})
	case "tools/list":
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": readOnlyTools(),
			},
		})
	case "tools/call":
		h.handleToolCall(r.Context(), w, req)
	default:
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrMethodNotFound, Message: fmt.Sprintf("method not found: %s", req.Method)},
		})
	}
}

func (h *Handler) handleInitialize(w http.ResponseWriter, req jsonRPCRequest) {
	protocolVersion := defaultProtocolVersion
	if len(bytes.TrimSpace(req.Params)) > 0 && !bytes.Equal(bytes.TrimSpace(req.Params), []byte("null")) {
		var params initializeParams
		if err := decodeSingleJSON(req.Params, &params, false); err != nil {
			writeJSON(w, http.StatusOK, jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "invalid initialize params"},
			})
			return
		}
		if supportedProtocolVersions[params.ProtocolVersion] {
			protocolVersion = params.ProtocolVersion
		}
	}

	version := "dev"
	if h.apiServer != nil && h.apiServer.Version() != "" {
		version = h.apiServer.Version()
	}

	writeJSON(w, http.StatusOK, jsonRPCResponse{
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
	})
}

func (h *Handler) handleToolCall(ctx context.Context, w http.ResponseWriter, req jsonRPCRequest) {
	var params toolCallParams
	if err := decodeSingleJSON(req.Params, &params, false); err != nil || strings.TrimSpace(params.Name) == "" {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: "tools/call requires params.name"},
		})
		return
	}

	if h.apiServer == nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  toolErrorResult("control plane API server is not initialized"),
		})
		return
	}

	switch params.Name {
	case "check_name":
		h.callCheckName(ctx, w, req.ID, params.Arguments)
	case "compare_names":
		h.callCompareNames(ctx, w, req.ID, params.Arguments)
	case "list_profiles":
		h.callListProfiles(w, req.ID, params.Arguments)
	case "get_status":
		h.callGetStatus(w, req.ID, params.Arguments)
	default:
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: rpcErrInvalidParams, Message: fmt.Sprintf("unknown tool: %s", params.Name)},
		})
	}
}

func (h *Handler) callCheckName(ctx context.Context, w http.ResponseWriter, id json.RawMessage, rawArgs json.RawMessage) {
	var args checkNameArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult("invalid check_name arguments: " + err.Error()),
		})
		return
	}

	apiReq := api.CheckRequest{
		Name:   args.Name,
		Expert: args.Expert,
	}
	if args.Profile != nil {
		p := api.CheckRequestProfile(*args.Profile)
		apiReq.Profile = &p
	}
	if len(args.TLDs) > 0 {
		tlds := args.TLDs
		apiReq.Tlds = &tlds
	}
	if len(args.Registries) > 0 {
		regs := make([]api.CheckRequestRegistries, len(args.Registries))
		for i, r := range args.Registries {
			regs[i] = api.CheckRequestRegistries(r)
		}
		apiReq.Registries = &regs
	}
	if len(args.Handles) > 0 {
		hdls := make([]api.CheckRequestHandles, len(args.Handles))
		for i, hdl := range args.Handles {
			hdls[i] = api.CheckRequestHandles(hdl)
		}
		apiReq.Handles = &hdls
	}

	resp, err := h.apiServer.CheckNameData(ctx, apiReq)
	if err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult(err.Error()),
		})
		return
	}

	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	})
}

func (h *Handler) callCompareNames(ctx context.Context, w http.ResponseWriter, id json.RawMessage, rawArgs json.RawMessage) {
	var args compareNamesArgs
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult("invalid compare_names arguments: " + err.Error()),
		})
		return
	}

	apiReq := api.CompareRequest{
		Names:  args.Names,
		Expert: args.Expert,
	}
	if args.Profile != nil {
		p := api.CompareRequestProfile(*args.Profile)
		apiReq.Profile = &p
	}
	if len(args.TLDs) > 0 {
		tlds := args.TLDs
		apiReq.Tlds = &tlds
	}
	if len(args.Registries) > 0 {
		regs := make([]api.CompareRequestRegistries, len(args.Registries))
		for i, r := range args.Registries {
			regs[i] = api.CompareRequestRegistries(r)
		}
		apiReq.Registries = &regs
	}
	if len(args.Handles) > 0 {
		hdls := make([]api.CompareRequestHandles, len(args.Handles))
		for i, hdl := range args.Handles {
			hdls[i] = api.CompareRequestHandles(hdl)
		}
		apiReq.Handles = &hdls
	}

	resp, err := h.apiServer.CompareCandidatesData(ctx, apiReq)
	if err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult(err.Error()),
		})
		return
	}

	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	})
}

func (h *Handler) callListProfiles(w http.ResponseWriter, id json.RawMessage, rawArgs json.RawMessage) {
	var empty struct{}
	if err := decodeOptionalEmptyArgs(rawArgs, &empty); err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult("invalid list_profiles arguments: " + err.Error()),
		})
		return
	}

	resp := h.apiServer.ListProfilesData()
	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(resp),
	})
}

func (h *Handler) callGetStatus(w http.ResponseWriter, id json.RawMessage, rawArgs json.RawMessage) {
	var empty struct{}
	if err := decodeOptionalEmptyArgs(rawArgs, &empty); err != nil {
		writeJSON(w, http.StatusOK, jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      id,
			Result:  toolErrorResult("invalid get_status arguments: " + err.Error()),
		})
		return
	}

	status := h.apiServer.StatusData()
	payload := map[string]any{
		"version":            h.apiServer.Version(),
		"inference_disabled": h.apiServer.IsInferenceDisabled(),
		"providers":          status.Providers,
	}
	writeJSON(w, http.StatusOK, jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  toolSuccessResult(payload),
	})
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
					"tlds":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional TLD list override"},
					"registries": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional package registry list override"},
					"handles":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional social handle list override"},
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

func isNotification(req jsonRPCRequest) bool {
	trimmedID := bytes.TrimSpace(req.ID)
	return len(trimmedID) == 0 || bytes.Equal(trimmedID, []byte("null"))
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
