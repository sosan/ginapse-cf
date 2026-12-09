// Package mcp — port of src/mcp/server.ts (wire surface).
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ginapse-go/internal/core"
)

const serverName = "ginapse"
const serverVersion = "0.1.0"

// NewServer builds the stdio MCP server with the 29-tool registry.
func NewServer(c *core.GinapseCore) (*mcp.Server, error) {
	s := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion}, nil)

	for _, name := range ToolRegistryOrder {
		n := name
		schemaJSON, err := marshalSchema(schemas[n])
		if err != nil {
			return nil, fmt.Errorf("mcp: schema de tool %q: %w", n, err)
		}
		s.AddTool(
			&mcp.Tool{
				Name:        n,
				Description: ToolDescriptions[n],
				InputSchema: json.RawMessage(schemaJSON),
			},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return handleCall(ctx, c, n, req)
			},
		)
	}
	return s, nil
}

// StdioTransport — shared transport accessor so cmd doesn't import the SDK.
func StdioTransport() mcp.Transport { return &mcp.StdioTransport{} }

func marshalSchema(s schema) ([]byte, error) {
	return json.Marshal(buildInputSchema(s))
}

// handleCall — CallToolResult handler: unknown tool → error, zod-style
// validation, dispatch, JS-shaped JSON output.
//
// A panic inside a core method is contained here as a tool error string
// (matching the TS behavior where a throw becomes String(err) on the wire)
// instead of killing the process through the SDK callback.
func handleCall(ctx context.Context, c *core.GinapseCore, name string, req *mcp.CallToolRequest) (result *mcp.CallToolResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "[ginapse/mcp] panic in %s: %v\n%s", name, r, debug.Stack())
			result = errorResult(fmt.Sprintf("Error: internal panic in %s: %v", name, r))
			err = nil
		}
	}()

	args := map[string]any{}
	if len(req.Params.Arguments) > 0 {
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return errorResult(fmt.Sprintf("Error: Invalid JSON arguments: %v", err)), nil
		}
	}

	if _, known := schemas[name]; !known {
		return errorResult("Unknown tool: " + name), nil
	}

	parsed, zerr, ok := ParseArgs(name, args)
	if !ok {
		return errorResult(zerr), nil
	}

	out, derr := Dispatch(c, name, parsed)
	if derr != nil {
		return errorResult(derr.Error()), nil // String(err) window preserved
	}

	text, terr := toolText(out)
	if terr != nil {
		return errorResult(fmt.Sprintf("Error: Failed to serialize tool result: %v", terr)), nil
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
		IsError: false,
	}, nil
}

// toolText — successResult: strings pass through; everything else is
// JSON.stringify(result, null, 2).
func toolText(result any) (string, error) {
	if s, ok := result.(string); ok {
		return s, nil
	}
	s, err := JSJSON(result)
	if err != nil {
		return "", err
	}
	return s, nil
}

func errorResult(message string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: "Error: " + message}},
		IsError: true,
	}
}
