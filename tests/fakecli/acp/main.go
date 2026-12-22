// Command fake-acp is a protocol fixture for the generic ACP Driver. It only
// speaks the ACP initialize/initialized JSON-RPC handshake and never touches
// private storage or credentials.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("fake-acp 1.0.0")
		return
	}
	if os.Getenv("FAKE_ACP_HANDSHAKE_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "initialize failed: "+os.Getenv("FAKE_ACP_HANDSHAKE_FAIL"))
		os.Exit(1)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		method, _ := msg["method"].(string)
		id := msg["id"]
		switch method {
		case "initialize":
			if os.Getenv("FAKE_ACP_AUTH_FAIL") != "" {
				write(map[string]any{
					"jsonrpc": "2.0", "id": id,
					"error": map[string]any{"code": -32000, "message": "login required"},
				})
				continue
			}
			sessionCaps := map[string]any{}
			if os.Getenv("FAKE_ACP_NO_LIST") == "" {
				sessionCaps["list"] = map[string]any{}
			}
			if os.Getenv("FAKE_ACP_ADVERTISE_FORK") != "" {
				sessionCaps["fork"] = map[string]any{}
			}
			loadSession := os.Getenv("FAKE_ACP_LOAD_SESSION") != ""
			write(map[string]any{
				"jsonrpc": "2.0", "id": id,
				"result": map[string]any{
					"protocolVersion": 1,
					"agentCapabilities": map[string]any{
						"loadSession":         loadSession,
						"promptCapabilities":  map[string]any{},
						"sessionCapabilities": sessionCaps,
					},
					"agentInfo": map[string]any{
						"name":    "fake-acp",
						"version": versionString(),
					},
				},
			})
		case "initialized":
			// Notification: no response.
		case "session/list":
			write(map[string]any{
				"jsonrpc": "2.0", "id": id,
				"result": map[string]any{"sessions": []any{}},
			})
		default:
			if id != nil {
				write(map[string]any{
					"jsonrpc": "2.0", "id": id,
					"error": map[string]any{"code": -32601, "message": "method not found"},
				})
			}
		}
	}
}

func versionString() string {
	if v := strings.TrimSpace(os.Getenv("FAKE_ACP_VERSION")); v != "" {
		return v
	}
	return "1.0.0-fake"
}

func write(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = os.Stdout.Write(append(b, '\n'))
}
