// mcp server tests — panic containment in handleCall (a panicking core
// method must surface as a tool error string, not kill the process).
package mcp

import (
	"context"
	"strings"
	"testing"

	mcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"ginapse-go/internal/core"
	"ginapse-go/internal/sched"
)

// A core built without a store: any tool that touches the DB panics with a
// nil-pointer dereference — exactly the class of crash recover() must contain.
func newBrokenCore() *core.GinapseCore {
	return core.NewGinapseCore(nil, nil, nil, sched.InlineScheduler{})
}

func TestHandleCallRecoversPanic(t *testing.T) {
	req := &mcp.CallToolRequest{}
	req.Params = &mcp.CallToolParamsRaw{Name: "mem_stats"}
	res, err := handleCall(context.Background(), newBrokenCore(), "mem_stats", req)
	if err != nil {
		t.Fatalf("recover must swallow the panic, got error: %v", err)
	}
	if res == nil {
		t.Fatal("nil result")
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if !strings.Contains(text.String(), "internal panic in mem_stats") {
		t.Fatalf("tool error text missing: %q", text.String())
	}
}
