package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestRunStdioUnreachableDaemonReturnsStructuredError(t *testing.T) {
	in := bytes.NewBufferString(`{"jsonrpc":"2.0","id":42,"method":"tools/list"}` + "\n")
	var out bytes.Buffer

	// Use an unreachable port/invalid URL so no real socket succeeds.
	err := RunStdio(context.Background(), "http://127.0.0.1:1/mcp", "", in, &out)
	if err != nil {
		t.Fatalf("RunStdio returned unexpected error: %v", err)
	}

	var resp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Error   *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
		t.Fatalf("failed to decode JSON-RPC error %q: %v", out.String(), err)
	}
	if resp.ID != 42 || resp.Error == nil || !strings.Contains(resp.Error.Message, "singularity-mcp daemon is not reachable") {
		t.Fatalf("unexpected error response: %+v", resp)
	}
}
