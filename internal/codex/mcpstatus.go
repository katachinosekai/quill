package codex

import (
	"encoding/json"

	"github.com/katachinosekai/quill/internal/protocol"
)

// MCPStatus reads provider status without granting management operations.
const MCPStatus = "codex_mcp_status"

func (b *bridge) readMCPStatus(ev *protocol.Event) error {
	if !b.ready || b.threadID == "" {
		return b.controlReply(ev.RequestID, "Codex session is not ready")
	}
	var req struct{ Request struct{ Cursor string } }
	if json.Unmarshal(ev.Raw, &req) != nil || len(req.Request.Cursor) > 4096 {
		return b.controlReply(ev.RequestID, "Invalid MCP status request")
	}
	params := map[string]any{"threadId": b.threadID, "limit": 40, "detail": "toolsAndAuthOnly"}
	if req.Request.Cursor != "" {
		params["cursor"] = req.Request.Cursor
	}
	return b.call("mcpServerStatus/list", params, func(reply rpcMessage) error {
		if reply.Error != nil {
			return b.controlReply(ev.RequestID, rpcError(reply))
		}
		return b.toQuill.Encode(json.RawMessage(protocol.ControlResponseLine(ev.RequestID, reply.Result)))
	})
}
