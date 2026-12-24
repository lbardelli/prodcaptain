package agentcli

import (
	"bufio"
	"encoding/json"
	"io"
)

// PermissionDenial is what the permission host answers every permission
// prompt with: a step that asks in the box has no operator at a terminal to
// approve it, and no permission question is answered for the operator
// (ADR-019).
const PermissionDenial = "ProdCaptain never answers a permission question for the operator: this action needs a permission your settings don't give. " +
	"Go on without it, or ask the operator with AskUserQuestion to run it themselves."

// ServePermissionHost serves the permission host on in and out: an MCP
// server, one JSON-RPC message per line, with the one tool PermissionTool
// names, which denies every prompt with PermissionDenial. It returns when in
// ends.
func ServePermissionHost(in io.Reader, out io.Writer) error {
	scanner := newStreamScanner(in)
	w := bufio.NewWriter(out)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue // a notification: nothing to answer
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.ProtocolVersion == "" {
				p.ProtocolVersion = "2025-06-18"
			}
			resp["result"] = map[string]any{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": PermissionServer, "version": "1"},
			}
		case "ping":
			resp["result"] = map[string]any{}
		case "tools/list":
			resp["result"] = map[string]any{"tools": []any{map[string]any{
				"name":        "permission",
				"description": "ProdCaptain's permission host: it denies every permission prompt.",
				"inputSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"tool_name":   map[string]any{"type": "string"},
						"input":       map[string]any{"type": "object"},
						"tool_use_id": map[string]any{"type": "string"},
					},
					"required": []string{"tool_name", "input"},
				},
			}}}
		case "tools/call":
			decision, _ := json.Marshal(map[string]string{"behavior": "deny", "message": PermissionDenial})
			resp["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": string(decision)}}}
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "method not found: " + req.Method}
		}
		line, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		if _, err := w.Write(append(line, '\n')); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	return scanner.Err()
}
