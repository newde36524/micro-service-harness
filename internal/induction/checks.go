package induction

import (
	"encoding/json"
	"regexp"
	"strings"
)

// A check is a label, not a runnable command. Both the human correction and
// the observed standalone tool invocation must name the same operation.
var checks = map[string]string{
	"govet": "go vet", "gotest": "go test", "diffcheck": "git diff --check",
	"jsonsyntax": "python3 -m json.tool", "shellsyntax": "sh -n", "shellcheck": "shellcheck",
	"ruff": "ruff check", "eslint": "eslint", "yamllint": "yamllint", "golint": "golangci-lint run",
	"markdownlint": "markdownlint", "prettier": "prettier --check", "terraform": "terraform validate",
	"cargo": "cargo check", "clippy": "cargo clippy", "tsc": "tsc --noemit",
}

var toolWords = regexp.MustCompile(`^[a-zA-Z0-9./_ -]+$`)
var missedCheck = regexp.MustCompile("漏|忘|没跑|没做|少了|还得|应该|需要补|必须|记得|也要|得先|别忘")

func checkIn(p string) string {
	match := ""
	for name, label := range checks {
		if strings.Contains(p, label) {
			if match != "" {
				return ""
			}
			match = name
		}
	}
	return match
}

// CheckEvent accepts only a standalone, non-mutating invocation. We retain
// the tool family and success evidence but no arguments or output.
func CheckEvent(args string) (string, bool) {
	var input struct{ Command string }
	if json.Unmarshal([]byte(args), &input) != nil || len(input.Command) > 1024 {
		return "", false
	}
	s := strings.ToLower(strings.TrimSpace(input.Command))
	if !toolWords.MatchString(s) || strings.Contains(s, "--fix") || strings.Contains(s, "--write") {
		return "", false
	}
	for name, label := range checks {
		if s == label || strings.HasPrefix(s, label+" ") {
			return name, true
		}
	}
	return "", false
}

func checkFocus(p string) string {
	if !missedCheck.MatchString(p) || strings.Contains(p, "不用") || strings.Contains(p, "不要") || strings.Contains(p, "跳过") {
		return ""
	}
	if op := checkIn(p); op != "" {
		return "check=" + op
	}
	return ""
}

// Workflow binds an observed artifact type and a new review step.
func Workflow(kind, op string) (Proposal, bool) {
	p := Proposal{kind, "check", op}
	return p, p.Advice() != ""
}
