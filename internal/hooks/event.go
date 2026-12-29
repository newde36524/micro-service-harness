package hooks

import (
	"encoding/json"
	"fmt"
	"github.com/newde36524/micro-service-harness/internal/memory"
	"io"
	"regexp"
	"slices"
	"strings"
)

type input struct {
	Model   string
	Active  bool   `json:"stop_hook_active"`
	Last    string `json:"last_assistant_message"`
	Name    string `json:"hook_event_name"`
	Session string `json:"session_id"`
	Turn    string `json:"turn_id"`
	Cwd     string
	Prompt  string
	Tool    string `json:"tool_name"`
	Call    string `json:"tool_use_id"`
	Request string `json:"request_id"`
	Attempt int    `json:"attempt_number"`
	Status  string
	Usage   struct {
		Input  int `json:"input_tokens"`
		Output int `json:"output_tokens"`
	} `json:"token_usage"`
	Args   json.RawMessage `json:"tool_input"`
	Result json.RawMessage `json:"tool_response"`
}

var id = regexp.MustCompile("^[a-zA-Z0-9._:-]{1,180}$")

// Decode only persists whitelisted metadata. Unrecognized or unlinked events are ignored.
func Decode(r io.Reader) (memory.Event, error) {
	var i input
	var e memory.Event
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&i); err != nil {
		return e, err
	}
	if !slices.Contains(Names, i.Name) || !id.MatchString(i.Session) || i.Name != "SessionStart" && !id.MatchString(i.Turn) {
		return e, nil
	}
	root, err := Root(i.Cwd)
	if err != nil {
		return e, nil
	}
	e = memory.Event{Root: root, Session: i.Session, Turn: i.Turn, Kind: i.Name}
	if id.MatchString(i.Model) {
		e.Model = i.Model
	}
	e.Active = i.Active
	e.Last = i.Last
	e.ToolArgs = string(i.Args)
	switch i.Name {
	case "UserPromptSubmit":
		e.Prompt = i.Prompt
	case "PostModelRequest":
		if !id.MatchString(i.Request) {
			return memory.Event{}, nil
		}
		e.Ref = fmt.Sprintf("%s:%d", i.Request, i.Attempt)
		if !slices.Contains([]string{"completed", "failed", "cancelled"}, i.Status) {
			i.Status = "unknown"
		}
		e.Summary = fmt.Sprintf("%s in=%d out=%d", i.Status, i.Usage.Input, i.Usage.Output)
	case "PreToolUse", "PostToolUse":
		if !id.MatchString(i.Call) {
			return memory.Event{}, nil
		}
		e.Ref = i.Call
		e.Summary = "other"
		switch i.Tool {
		case "Write", "Edit", "MultiEdit":
			e.Summary = "edit"
		case "apply_patch":
			e.Summary = "patch"
		case "Bash", "exec_command", "shell_command":
			e.Summary = "shell"
			var arg struct{ Command, Cmd string }
			_ = json.Unmarshal(i.Args, &arg)
			cmd := strings.TrimSpace(arg.Command)
			if cmd == "" {
				cmd = strings.TrimSpace(arg.Cmd)
			}
			if strings.ContainsAny(cmd, ";&|<>$`\n") {
				cmd = ""
			}
			if strings.HasPrefix(cmd, "golangci-lint run ") && strings.Contains(" "+cmd+" ", " --fix ") || strings.HasPrefix(cmd, "gofmt -w ") || cmd == "make lint" {
				e.Summary = "lint-fix"
			}
			if cmd == "go test" || strings.HasPrefix(cmd, "go test ") {
				e.Summary = "go-test"
			}
		}
		if i.Name == "PostToolUse" {
			var result struct {
				Exit *int `json:"exitCode"`
			}
			if json.Unmarshal(i.Result, &result) == nil && result.Exit != nil {
				e.Summary += fmt.Sprintf(" exit=%d", *result.Exit)
			} else {
				e.Summary += " exit=unknown"
				var output string
				if json.Unmarshal(i.Result, &output) == nil && (strings.Contains(output, "FAIL\t") || strings.Contains(output, "undefined:")) {
					e.Summary += " error-signal"
				}
			}
		}
	}
	return e, nil
}

// Reply returns developer context only when approved rules matched.
func Reply(w io.Writer, advice string) error {
	if advice == "" {
		return nil
	}
	return json.NewEncoder(w).Encode(object{"hookSpecificOutput": object{"hookEventName": "UserPromptSubmit", "additionalContext": advice}})
}
