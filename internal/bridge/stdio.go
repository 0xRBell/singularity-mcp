package bridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// RunStdio forwards newline-delimited JSON-RPC MCP traffic from stdin to the local daemon's
// Streamable HTTP /mcp endpoint and writes responses back to stdout.
func RunStdio(ctx context.Context, daemonURL, authToken string, stdin io.Reader, stdout io.Writer) error {
	if daemonURL == "" {
		daemonURL = "http://127.0.0.1:4737/mcp"
	}
	client := &http.Client{}
	scanner := bufio.NewScanner(stdin)
	// Allow up to 16MB JSON-RPC messages.
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	var sessionID string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, daemonURL, bytes.NewBufferString(line))
		if err != nil {
			writeBridgeError(stdout, line, fmt.Sprintf("invalid daemon URL %s: %v", daemonURL, err))
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if authToken != "" {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}

		resp, err := client.Do(req)
		if err != nil {
			writeBridgeError(stdout, line, fmt.Sprintf(
				"singularity-mcp daemon is not reachable at %s (%v). Start it with `singularity-mcp`.",
				daemonURL, err,
			))
			continue
		}

		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			sessionID = sid
		}

		ct := resp.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "text/event-stream") {
			forwardSSE(resp.Body, stdout)
			_ = resp.Body.Close()
			continue
		}

		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			writeBridgeError(stdout, line, fmt.Sprintf("read daemon response: %v", readErr))
			continue
		}
		if resp.StatusCode >= 400 {
			writeBridgeError(stdout, line, fmt.Sprintf("daemon returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))))
			continue
		}

		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 {
			_, _ = stdout.Write(trimmed)
			_, _ = stdout.Write([]byte("\n"))
		}
	}
	return scanner.Err()
}

func forwardSSE(r io.Reader, stdout io.Writer) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			if payload != "" {
				_, _ = stdout.Write([]byte(payload + "\n"))
			}
		}
	}
}

func writeBridgeError(stdout io.Writer, rawReq string, msg string) {
	var parsed struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal([]byte(rawReq), &parsed)
	// Notifications without an ID do not receive JSON-RPC error responses.
	if len(parsed.ID) == 0 || string(parsed.ID) == "null" {
		return
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      parsed.ID,
		"error": map[string]any{
			"code":    -32001,
			"message": msg,
		},
	}
	b, _ := json.Marshal(resp)
	_, _ = stdout.Write(append(b, '\n'))
}
