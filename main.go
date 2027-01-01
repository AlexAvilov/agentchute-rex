package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AlexAvilov/agentchute-rex/internal/chute"
	"github.com/AlexAvilov/agentchute-rex/wake"
)

// Set by the release build.
var version = "dev"

//go:embed docs/agents-block.md
var instructions string

//go:embed wake/codex-rule.lua
var codexRule string

//go:embed wake/grok-rule.lua
var grokRule string

//go:embed wake/antigravity-rule.lua
var antigravityRule string

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println("agentchute-rex", version)
		return
	}
	server := os.Getenv("AGENTCHUTE_REX_SERVER")
	if server == "" {
		server = os.Getenv("REX_SERVER")
	}
	if len(os.Args) > 1 && os.Args[1] == "wake" {
		if exe, err := wake.FindRex(); err == nil {
			os.Setenv("PATH", filepath.Dir(exe)+":"+os.Getenv("PATH"))
		}
	}
	app := chute.App{
		Version:      version,
		Home:         os.Getenv("AGENTCHUTE_REX_HOME"),
		Pane:         os.Getenv("REX_BLOCK"),
		Rex:          chute.Client{Server: server},
		Instructions: instructions,
		Rules:        codexRule + "\n" + grokRule + "\n" + antigravityRule,
		Wake:         wake.Start,
		Invite:       wake.Invite,
		WakeStatus:   wake.Status,
		Out:          os.Stdout,
		Err:          os.Stderr,
	}
	if err := app.Run(os.Args[1:]...); err != nil {
		fmt.Fprintln(os.Stderr, "agentchute-rex:", err)
		os.Exit(1)
	}
}
