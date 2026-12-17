package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func logInvocation(args []string) {
	path := os.Getenv("FAKE_CLAUDE_LOG_FILE")
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(args, " "))
		_ = f.Close()
	}
}

func main() {
	args := os.Args[1:]
	logInvocation(args)
	if secret := os.Getenv("FAKE_CLAUDE_SECRET"); secret != "" {
		fmt.Fprintln(os.Stderr, "secret "+secret)
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("2.1.339 (Claude Code) fake")
		return
	}
	if len(args) >= 1 && args[0] == "agents" {
		if os.Getenv("FAKE_CLAUDE_AGENTS_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "agents failed")
			os.Exit(1)
		}
		if v := os.Getenv("FAKE_CLAUDE_AGENTS_JSON"); v != "" {
			fmt.Println(v)
			return
		}
		if p := os.Getenv("FAKE_CLAUDE_AGENTS_FILE"); p != "" {
			if data, err := os.ReadFile(p); err == nil {
				fmt.Print(string(data))
				return
			}
		}
		fmt.Println("[]")
		return
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		if os.Getenv("FAKE_CLAUDE_AUTH_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "auth failed")
			os.Exit(1)
		}
		if v := os.Getenv("FAKE_CLAUDE_AUTH_JSON"); v != "" {
			fmt.Println(v)
			return
		}
		fmt.Println(`{"loggedIn":true,"apiProvider":"fake","secret":"ignored"}`)
		return
	}
	if len(args) >= 2 && args[0] == "logs" {
		if v := os.Getenv("FAKE_CLAUDE_LOGS_TEXT"); v != "" {
			fmt.Println(v)
			return
		}
		if p := os.Getenv("FAKE_CLAUDE_LOGS_FILE"); p != "" {
			if data, err := os.ReadFile(p); err == nil {
				fmt.Print(string(data))
				return
			}
		}
		fmt.Fprintln(os.Stderr, "session not found")
		os.Exit(1)
	}
	if len(args) >= 1 && args[0] == "doctor" {
		fmt.Println("doctor should not be called")
		return
	}
	fmt.Fprintln(os.Stderr, "unsupported arguments")
	os.Exit(2)
}
