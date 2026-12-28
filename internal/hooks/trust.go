package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"
)

// Trust queries the installed Codex CLI only during an explicit doctor command.
// Unknown CLI versions, startup failures and timeouts never imply trust.
func Trust(root, exe string) string {
	return trustCommand(root, handler(exe))
}

func TrustUser(root, exe string) string { return trustCommand(root, handler(exe)+" --family") }

func trustCommand(root, command string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", "app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return "unknown"
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "unknown"
	}
	if cmd.Start() != nil {
		return "unknown"
	}
	defer func() { in.Close(); cancel(); cmd.Wait() }()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	hello := object{"clientInfo": object{"name": "harness_doctor", "version": "1"}, "capabilities": object{"experimentalApi": true}}
	for i, msg := range []object{
		{"id": 0, "method": "initialize", "params": hello},
		{"method": "initialized", "params": object{}},
		{"id": 2, "method": "hooks/list", "params": object{"cwds": []string{root}}},
	} {
		if enc.Encode(msg) != nil {
			return "unknown"
		}
		if i == 1 {
			continue
		}
		for {
			var response struct {
				ID     *int
				Error  json.RawMessage
				Result struct {
					Data []struct {
						Hooks []struct {
							Command, TrustStatus string
							Enabled              bool
						}
					}
				}
			}
			if dec.Decode(&response) != nil {
				return "unknown"
			}
			if response.ID == nil || *response.ID != i {
				continue
			}
			if len(response.Error) > 0 {
				return "unknown"
			}
			if i == 0 {
				break
			}
			seen, trusted := 0, 0
			for _, group := range response.Result.Data {
				for _, h := range group.Hooks {
					if h.Command == command {
						seen++
						if h.TrustStatus == "trusted" && h.Enabled {
							trusted++
						}
					}
				}
			}
			if seen == 0 {
				return "unknown"
			}
			return fmt.Sprintf("%d/%d", trusted, seen)
		}
	}
	return "unknown"
}
