# Install and Daily Use

## Once

1. Put `export PATH="$HOME/.local/bin:$PATH"` in your shell startup file if needed. Open a new Rex shell and install the newest release (or build from this repo with `go build -o ~/.local/bin/agentchute-rex .`).
   ```sh
   mkdir -p ~/.local/bin ~/.config/rex
   curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute-rex/main/install.sh | sh
   command -v rex && command -v agentchute-rex
   ```
   Both commands must print a path. For Claude Code check Rex's own hook with `rex skill status` and install it with `rex skill setup` if missing.
2. Take old AgentChute out of the team folder and every folder above it with `agentchute remove --control-repo FOLDER` ([how](../README.md#switching-from-agentchute)), or choose a folder without it. Check user settings for old AgentChute hooks too, especially `~/.claude/settings.json` and `~/.codex/hooks.json`: `agentchute uninstall` takes them out and leaves other programs' hooks, such as Rex's, alone.
3. In each team folder run `agentchute-rex init` before Rex first loads the next step. This updates `AGENTS.md` and writes `~/.agentchute-rex/rex.lua` with the reopen rules and the full path to the wake program.
   **Avoid `rex config check` on any file that starts or loads the wake script.** Rex executes the config during the check. Even a test config can replace the live wake script. Use `sh docs/test.sh` from this repo to check just the rules.
   For Claude Code, **create `CLAUDE.md` if missing** and ensure it contains the line `@AGENTS.md`. Without that import Claude Code may skip `AGENTS.md` whenever a `CLAUDE.md` exists in the folder or above it (your own `~/.claude/CLAUDE.md` does not count); `init` warns then.
4. **Before starting agents**, [set permissions for each agent](agents.md#permissions-two-ways) so it can run `agentchute-rex` unattended. Use the start options in that guide. Otherwise a mail command can stop for approval or fail.
5. Add this line to `~/.config/rex/init.lua`, then run `rex config reload`.
   ```lua
   local ok, err = pcall(dofile, os.getenv("HOME") .. "/.agentchute-rex/rex.lua"); if not ok then print(err) end
   ```
   Never add lines to `~/.agentchute-rex/rex.lua`: `init`, and `update` when it refreshes the file, replace it whole, so added lines are lost. Put your own lines in `~/.config/rex/init.lua` after the line that loads `rex.lua`. Rex allows reopening in any folder by default. Put any `rex.set("resume.trust.<agent>.dir", "~/code")` limit (`claude`, `codex`, `grok`, `agy`) **after** that line. The bundled rules overwrite earlier limits for Codex, Grok and Antigravity. Include the folders you want to reopen, including any Grok worktrees outside the repo.

## Every day

- Start agents in the team folder with the permission options you chose (`claude`, `codex`, `agy --no-server`, `grok`). Local idle panes join by themselves. [Invite remote agents](remote.md) with `agentchute-rex remote HOST PANE`.
- Use `codex --no-daemon` or set `daemon_auto_start = false` under `[features]` in `~/.codex/config.toml`. Plain `codex` can still attach to an existing shared server.
- **On first start in a new folder**, Claude Code, Codex and Grok ask about folder trust. Antigravity asks too unless the folder or a parent is in `trustedWorkspaces`. Approve only folders you trust. In a trusted folder Grok also runs `~/.claude/settings.json` hooks unless you set `hooks = false` under `[compat.claude]` in `~/.grok/config.toml`.
- **To update `agentchute-rex`**, run `agentchute-rex update` yourself in a Rex shell pane and type `yes`. It updates the program, `rex.lua`, each active team folder (skipping any team you switched off) and a running wake script, and tells you when `rex config reload` is needed; running agents keep their old instructions until restarted. Without GitHub, or after installing an older release with `curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute-rex/main/install.sh | AGENTCHUTE_REX_VERSION=vX.Y.Z sh`, run `agentchute-rex init` in each team folder and `rex config reload`. After updating Codex, run `rex config reload` once.
- **Before moving a team folder**, read any outstanding mail. A new path starts a separate team. To read the old mail, restore the original path before the seven-day retention period ends.

## Permissions across restarts

The full list of what each agent needs, and how to run with permission checks on, is in [agents.md](agents.md).

Restart permissions come from the start command and saved settings. Grok and Antigravity need at least one in-pane `join`, `check` or `send` to report a conversation. Until then the pane reopens as a shell.
- **Claude Code** keeps its permission options through Rex's built-in rule.
- **Antigravity** keeps `--dangerously-skip-permissions`, `--mode` and `--settings` through `wake/antigravity-rule.lua`.
- **Grok** keeps `--always-approve`, `--permission-mode` and the allow and deny rules through `wake/grok-rule.lua`.
- **Codex** skips its conversation report with sandbox, approval, approval bypass or `-c` flags. Set `sandbox_mode` and `approval_policy` in `~/.codex/config.toml` or the trusted team folder's `.codex/config.toml`.

## See it working

Joined panes take their short name (such as `fable-high`, `astra-xhigh`, `grok-4.7-high`, `agy-carbon-high`) in Rex's left panel. Inside any joined agent (`!agentchute-rex who`, or ask the agent to run `agentchute-rex who`), each teammate prints as `<name> <pane> [host]  <state>  <N> new  <N> overdue`. If `who` warns that no wake script is running, check `~/.agentchute-rex/wake.log`. Waiting mail stays silent until the script restarts. A working `join` or `send` restarts a previously installed script. `check` does not restart it. See [the wake script](../PROTOCOL.md#the-wake-script) for clearing a failed count’s one-hour wait.

## Switch it off

- **One pane:** run `agentchute-rex leave` inside that agent (`!agentchute-rex leave`). It stays out across restarts until `agentchute-rex join <name>`.
- **One team folder:** first disconnect its [remote hosts](remote.md) (`agentchute-rex remote` lists them), then delete `.agentchute-rex/` in that folder (waiting mail goes with it) and remove the `<!-- agentchute-rex begin -->` ... `<!-- agentchute-rex end -->` block from its `AGENTS.md`.
- **Whole machine:** disconnect [remote hosts](remote.md) first, then remove the `~/.agentchute-rex/rex.lua` line from `~/.config/rex/init.lua`, run `rex config reload`, stop any remaining links and wake scripts with `pkill -f '(^|/)agentchute-rex link |/\.agentchute-rex/(link-[^/]+/)?wake\.lua'`, and delete `~/.agentchute-rex/` (each team folder's `.agentchute-rex/` and `AGENTS.md` block remain until removed as above).
