// Package mcp implements SleekLocal's ultra-lightweight thin MCP server (stdio default + hardened --http).
// CRITICAL INVARIANT: This package MUST NEVER import modernc.org/sqlite or internal/state.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/ipc"
)

// RPCCaller bridges MCP tool calls to slpressd over its verified Windows Named Pipe.
type RPCCaller interface {
	Call(ctx context.Context, op string, params any, out any) error
}

// PipeCaller calls slpressd via ipc.CallPipe.
type PipeCaller struct {
	Opts ipc.ClientOptions
}

func (p PipeCaller) Call(ctx context.Context, op string, params any, out any) error {
	_, err := ipc.CallPipe(ctx, p.Opts, op, params, out)
	return err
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

type jsonRPCNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// NotifyFunc emits an asynchronous JSON-RPC notification (e.g., notifications/progress) when supported.
type NotifyFunc func(notif jsonRPCNotification)

// Server handles MCP JSON-RPC 2.0 requests and routes tool invocations to slpressd.
type Server struct {
	version string
	caller  RPCCaller
	tools   []ToolDef

	wg sync.WaitGroup
}

// NewServer constructs a thin MCP Server backed by caller.
func NewServer(version string, caller RPCCaller) *Server {
	return &Server{
		version: version,
		caller:  caller,
		tools:   AllTools(),
	}
}

// Wait blocks until any active progress-notification watcher goroutines finish.
func (s *Server) Wait() {
	s.wg.Wait()
}

// HandleRaw processes one JSON-RPC 2.0 message and returns a response (nil for notifications).
func (s *Server) HandleRaw(ctx context.Context, raw []byte, notify NotifyFunc) *jsonRPCResponse {
	var req jsonRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "Parse error: " + err.Error()},
		}
	}

	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &initParams)
		proto := initParams.ProtocolVersion
		if proto == "" {
			proto = "2025-03-26"
		}
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    "sleeklocal-press",
					"version": s.version,
				},
				"instructions": AgentInstructions,
			},
		}

	case "notifications/initialized", "notifications/cancelled":
		return nil

	case "ping":
		if isNotification {
			return nil
		}
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}

	case "tools/list":
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.tools,
			},
		}

	case "tools/call":
		var callParams struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      *struct {
				ProgressToken any `json:"progressToken,omitempty"`
			} `json:"_meta,omitempty"`
		}
		if err := json.Unmarshal(req.Params, &callParams); err != nil || callParams.Name == "" {
			return &jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "Invalid tools/call params: missing tool name"},
			}
		}

		data, asyncJob, err := s.dispatchTool(ctx, callParams.Name, callParams.Arguments)
		if err != nil {
			apiErr := ipc.AsAPIError(err)
			errEnvelope := map[string]any{
				"schema":    ipc.SchemaVersion,
				"ok":        false,
				"code":      apiErr.Code,
				"message":   apiErr.Message,
				"hint":      apiErr.Hint,
				"retryable": apiErr.Retryable,
			}
			textBytes, _ := json.Marshal(errEnvelope)
			return &jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{
						{"type": "text", "text": string(textBytes)},
					},
				},
			}
		}

		// If the client supplied a progressToken and this call launched an async job,
		// emit MCP notifications/progress updates as the job advances until completion.
		if asyncJob != nil && notify != nil && callParams.Meta != nil && callParams.Meta.ProgressToken != nil {
			s.startProgressWatcher(ctx, asyncJob.JobID, callParams.Meta.ProgressToken, notify)
		}

		payloadText := formatSuccessEnvelope(data)
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"isError": false,
				"content": []map[string]any{
					{"type": "text", "text": payloadText},
				},
			},
		}

	default:
		if isNotification {
			return nil
		}
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: fmt.Sprintf("Method not found: %s", req.Method)},
		}
	}
}

// formatSuccessEnvelope produces a flat JSON object with `"schema": 1, "ok": true` merged at top level
// so async jobs return `{ "schema": 1, "ok": true, "job_id": "...", "status": "running", "stage": "..." }`.
func formatSuccessEnvelope(data any) string {
	raw, err := json.Marshal(data)
	if err != nil {
		b, _ := json.Marshal(map[string]any{"schema": ipc.SchemaVersion, "ok": true, "data": data})
		return string(b)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil && obj != nil {
		obj["schema"] = ipc.SchemaVersion
		obj["ok"] = true
		b, err := json.Marshal(obj)
		if err == nil {
			return string(b)
		}
	}
	b, _ := json.Marshal(map[string]any{"schema": ipc.SchemaVersion, "ok": true, "data": data})
	return string(b)
}

func (s *Server) startProgressWatcher(ctx context.Context, jobID string, token any, notify NotifyFunc) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		lastStage := ""
		lastProgress := -1
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				var info ipc.JobInfo
				pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				err := s.caller.Call(pCtx, ipc.OpJobStatus, ipc.JobStatusParams{JobID: jobID}, &info)
				cancel()
				if err != nil {
					return
				}
				if info.Stage != lastStage || info.Progress != lastProgress {
					lastStage = info.Stage
					lastProgress = info.Progress
					notify(jsonRPCNotification{
						JSONRPC: "2.0",
						Method:  "notifications/progress",
						Params: map[string]any{
							"progressToken": token,
							"progress":      info.Progress,
							"total":         100,
							"message":       info.Stage,
						},
					})
				}
				if info.Status != "running" {
					return
				}
			}
		}
	}()
}
