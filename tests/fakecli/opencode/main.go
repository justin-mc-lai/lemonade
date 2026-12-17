package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func logInvocation(args []string) {
	path := os.Getenv("FAKE_OPENCODE_LOG_FILE")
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
	if secret := os.Getenv("FAKE_OPENCODE_SECRET"); secret != "" {
		fmt.Fprintln(os.Stderr, "secret "+secret)
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("2.4.3-fake")
		return
	}
	if len(args) == 1 && args[0] == "models" {
		if msg := os.Getenv("FAKE_OPENCODE_MODELS_FAIL"); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
		if v := os.Getenv("FAKE_OPENCODE_MODELS"); v != "" {
			fmt.Print(v)
			return
		}
		fmt.Print("fake/opencode-model\nfake/opencode-fast\n")
		return
	}
	if len(args) >= 2 && args[0] == "--standalone" && args[1] == "session" {
		if len(args) >= 3 && args[2] == "list" {
			if os.Getenv("FAKE_OPENCODE_LIST_FAIL") == "1" {
				fmt.Fprintln(os.Stderr, "list failed")
				os.Exit(1)
			}
			if p := os.Getenv("FAKE_OPENCODE_LIST_FILE"); p != "" {
				if data, err := os.ReadFile(p); err == nil {
					fmt.Print(string(data))
					return
				}
			}
			if v := os.Getenv("FAKE_OPENCODE_LIST_JSON"); v != "" {
				fmt.Println(v)
				return
			}
			fmt.Println("[]")
			return
		}
		if len(args) >= 4 && args[2] == "export" {
			id := args[3]
			if dir := os.Getenv("FAKE_OPENCODE_EXPORT_DIR"); dir != "" {
				if data, err := os.ReadFile(filepath.Join(dir, id+".json")); err == nil {
					fmt.Print(string(data))
					return
				}
				fmt.Fprintln(os.Stderr, "session not found: "+id)
				os.Exit(1)
			}
			if v := os.Getenv("FAKE_OPENCODE_EXPORT_JSON"); v != "" {
				fmt.Println(v)
				return
			}
			fmt.Fprintln(os.Stderr, "session not found: "+id)
			os.Exit(1)
		}
	}
	fmt.Fprintln(os.Stderr, "unsupported arguments")
	os.Exit(2)
}
