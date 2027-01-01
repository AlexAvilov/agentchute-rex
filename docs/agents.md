# What each agent needs

This page says, for each agent, what it takes to join a team, get mail, and come back after a Rex restart with nobody typing. It also says what to do if you do not want to run your agents with permission checks off.

Everything marked **tried** was run with real agents on a private Rex server on 2026-12-29: Rex 1.0.1, Claude Code 2.1.358, Codex 0.180.0, Grok 1.0.122, Antigravity (`agy`) 1.6.5. Other versions may behave differently.

## Needed once, for every agent

| What | Why | Without it |
|---|---|---|
| `agentchute-rex` on your `PATH` | Agents run it to join, read and send. | Nothing works. |
| One line in `~/.config/rex/init.lua` loading `~/.agentchute-rex/rex.lua` (see [install.md](install.md)) | Loads the three bundled reopen rules and starts the wake script, which joins idle agents and types the wake line when mail arrives. | No automatic join, no wake, and none of the bundled reopen rules for Codex, Grok and Antigravity. The commands still work by hand. |
| `agentchute-rex init` once in each team folder (and again after updating `agentchute-rex`) | Makes the team folder, adds a short block to `AGENTS.md` (warning if an old AgentChute block sits in that folder or above it), and writes `~/.agentchute-rex/rex.lua`. | Agents started there are not a team (and `rex.lua` is not written yet). |
| The agent reads `AGENTS.md` | The block tells it how to join, read and reply. | It is still joined and woken, but does not know what the wake line means. |
| The agent is started in a Rex pane, as itself (`claude`, `codex`, `grok`, `agy`), not inside a wrapper | The pane is the address. Rex has to see the agent as the program in front. | It is not found. |

## Per agent

| | Claude Code | Codex | Grok | Antigravity |
|---|---|---|---|---|
| Start it as | `claude` | `codex --no-daemon` | `grok` | `agy --no-server` |
| Reads `AGENTS.md` | Create `CLAUDE.md` if missing and include `@AGENTS.md` on its own line | Yes | Only in a folder it trusts | Yes |
| First start in a new folder | Asks "Trust this folder?" once | Asks "Trust this folder?" once | Asks to trust the folder once (`--trust` skips the question) | Asks once unless the folder (or a parent like `~/code`) is in `trustedWorkspaces` |
| Who tells Rex which conversation to reopen | Rex's own start hook (`rex skill setup` installs it) | Codex itself | `agentchute-rex` on `join`, `check` and `send` | `agentchute-rex` on `join`, `check` and `send` |
| Rule that lets Rex reopen it | Built into Rex | `wake/codex-rule.lua` (in `rex.lua`) | `wake/grok-rule.lua` (in `rex.lua`) | `wake/antigravity-rule.lua` (in `rex.lua`) |
| Options kept after a restart | Yes | Session options if Codex reports the conversation. Use settings for sandbox and approval. | Session options. Rex reuses the reported folder. | Session options |
| After the agent is updated | Nothing | `rex config reload` | Nothing | Nothing |
| Join, wake, read, reply | tried | tried | tried | tried |
| Comes back after a restart | tried | tried | tried | tried |

### Claude Code

- **Restart:** needs Rex's own hook. Check with `rex skill status`; install with `rex skill setup`. Rex's built-in rule keeps the options that shape a session, such as `--model`, `--permission-mode` and `--dangerously-skip-permissions`.
- **Will not come back:** a Claude started with `--print`, or with an option Rex's rule does not list.

### Codex

- **Shared server off.** With Codex's shared background server, commands run with the identity of another pane, so mail goes to the wrong pane. Put `daemon_auto_start = false` under `[features]` in `~/.codex/config.toml`, or start it as `codex --no-daemon`. A plain `codex` can still attach to a shared server that something else started.
- **Restart: no sandbox, approval, bypass or `-c` options on the command line.** A Codex started with any of them does not tell Rex its conversation and comes back as a plain shell. Put what you want in Codex settings instead (next section) and start plain `codex`.
- **Restart: our rule is needed.** Codex reports the full path of its program, with the version in it, and Rex trusts only a path the rule names. `wake/codex-rule.lua` (written into `~/.agentchute-rex/rex.lua` by `agentchute-rex init`) looks the installed versions up when Rex loads its config. So after each Codex update run `rex config reload` once (and after updating `agentchute-rex`, run `agentchute-rex init` and `rex config reload`), or the updated Codex comes back as a shell.
- Rex accepts `--remote`, `--remote-auth-token-env`, `--cloud`, `--env` and `--dangerously-bypass-hook-trust` when Codex reports a conversation. It drops `--worktree`, `--cd` and `-C` because it already reopens the reported folder. Those flags were checked with test programs standing in for Codex, not with a real Codex. A Codex that reopens outside its original team folder cannot inherit that team. The checkout location for a real `codex --worktree` was not verified.

### Grok

- **Restart:** Grok does not tell Rex anything by itself. `agentchute-rex` reports the conversation from inside the pane on `join`, `check` and `send` (the `AGENTS.md` block starts the first turn with `join`). A Grok that never ran an `agentchute-rex` command in its pane has not reported a conversation yet and comes back as a shell.
- **Rule:** `wake/grok-rule.lua` (in `~/.agentchute-rex/rex.lua`). Unlike Codex, no `rex config reload` is needed after a Grok update when started as `grok`: `agentchute-rex` reports the bare word `grok`, which Rex looks up on `PATH` to the unversioned `~/.grok/bin/grok` symlink (the same way `~/.local/bin/claude` works).
- **Trust:** Grok loads `AGENTS.md` only in a folder it trusts (via its first-start prompt or `--trust`). In any trusted folder Grok also runs hooks from `~/.claude/settings.json` by default; set `hooks = false` under `[compat.claude]` in `~/.grok/config.toml` to keep Claude hooks out (unlike an exported `GROK_CLAUDE_HOOKS_ENABLED=0`, the config setting survives a restart).
- Rex reopens the reported folder directly, so the rule drops `--cwd` and `-w` / `--worktree`. A returning Grok pane keeps its team at the root of its recorded linked checkout or in a subfolder, including one selected by `--cwd`. Grok worktrees can be under `~/.grok/worktrees` or an absolute `$GROK_HOME/worktrees`. Rex preserves the pane’s `GROK_HOME`. The wake script and senders read that value from Grok itself. A Rex directory limit must cover the checkout for it to reopen.

### Antigravity

- **Start with `--no-server`.** With Antigravity's shared server, commands do not run under the pane's own `agy`, and the program cannot tell which pane called it.
- **Restart:** as for Grok, `agentchute-rex` reports `--conversation <uuid>` from inside the pane on `join`, `check` and `send` (using `ANTIGRAVITY_CONVERSATION_ID` and `OSC7577_TOKEN` from the foreground `agy`, skipping subagents); an empty Antigravity that never ran an `agentchute-rex` command in its pane comes back as a shell. `wake/antigravity-rule.lua` (in `~/.agentchute-rex/rex.lua`) keeps allowed session flags and drops `-i`.
- **Name:** model and effort are read from `~/.gemini/antigravity-cli/settings.json`, or from `--model` and `--effort`.

## Permissions: two ways

AgentChute needs one thing from an agent: that it may run `agentchute-rex` without asking a person. How you give that is your choice. On either way, start Codex with its shared server off (`codex --no-daemon`, see [Codex](#codex)) and Antigravity as `agy --no-server`.

Permissions after a restart come from the start line (or saved config files), not from changes made mid-session: if you start an agent with permission checks off and turn them back on during the session, a restart turns them off again.

### Way 1: permission checks off

The agent may do anything without asking. Nothing more to set up for AgentChute.

| Agent | How | Kept after a restart |
|---|---|---|
| Claude Code | `claude --dangerously-skip-permissions` | Yes |
| Codex | In `~/.codex/config.toml`: `sandbox_mode = "danger-full-access"` and `approval_policy = "never"`. Not `--dangerously-bypass-approvals-and-sandbox` on the command line: then it does not come back. | Yes, it is a setting |
| Grok | `grok --always-approve` | Yes |
| Antigravity | `agy --no-server --dangerously-skip-permissions` | Yes |

The Codex settings hold for every Codex you start, also outside AgentChute. To limit them to one team, put the two lines in that folder's `.codex/config.toml` instead. Codex uses that file only in a folder it trusts.

### Way 2: permission checks on, one program allowed

These settings allow the plain mail command to run unattended. Other commands follow each agent’s policy. Codex with `approval_policy = "never"` and Grok with `dontAsk` can deny commands without asking. All four agents exchanged mail with these settings.

| Agent | What to set | Where |
|---|---|---|
| Claude Code | `{"permissions": {"allow": ["Bash(agentchute-rex:*)"]}}` | `.claude/settings.json` in the team folder, or `~/.claude/settings.json` |
| Codex | `sandbox_mode = "workspace-write"` and `approval_policy = "never"` | `.codex/config.toml` in the team folder, or `~/.codex/config.toml` |
| | `prefix_rule(pattern = ["agentchute-rex"], decision = "allow")` | `.codex/rules/default.rules` in the team folder |
| Grok | `grok --permission-mode dontAsk --allow 'Bash(agentchute-rex *)'` | On the start command. Rex keeps both after a restart. |
| Antigravity | `agy --no-server --mode accept-edits`, and `"permissions": {"allow": ["command(agentchute-rex)"]}` | The setting goes in `~/.gemini/antigravity-cli/settings.json`, or in `--settings` on the start command |

Things to know on this way:

- **How it was tried:** Codex and Grok exactly as in the table. For Claude and Antigravity the same setting was passed with `--settings` on the start command, not from the file (in `agy`, `--settings` is session-only without writing `~/.gemini`, and can also include `"trustedWorkspaces"`).

- **Codex:** the mail program has to run outside the sandbox, because it talks to Rex and writes its own small files in the home folder. That is what the rule line is for. With `approval_policy = "never"`, anything else the sandbox stops simply fails, Codex does not ask.
- **Antigravity:** use `--mode accept-edits`, not `--mode auto`. `auto` needs the operating system's sandbox, and that blocks the mail program.
- **The whole program is allowed, and only as a plain command.** The settings above cover every `agentchute-rex` subcommand, also `remote`, which sets up another machine. `agentchute-rex send --reply-to <id> --body '<text>'` runs without a question. A command that first writes a file and then sends it (`printf ... > file && agentchute-rex send --body-file file`) can need separate approval or be denied. The `AGENTS.md` block asks agents to use `--body` for that reason.
- **`update` refuses inside an agent.** Although the rules above allow the whole program, `agentchute-rex update` runs only as the foreground command of a Rex pane's own terminal, and only after the word `yes` is typed there. It refuses inside any agent's pane (whatever the agent is called), from a pipe, in the background, below a known agent, and outside Rex. So an agent that is only allowed to run `agentchute-rex` cannot update, however a piece of mail words it, and a stray key does not update either. It does not protect against a program of the same user that is allowed to run anything (or allowed to run `rex`, as in Way 1): such a program can already download and run what it likes, open a pane and type into it, or replace the program file.
- **If an agent asks**, answer the prompt. The wake script waits when Rex reports a blocked agent. Prompts the agent does not report can still receive a wake line.

## If you skip a step

| You leave out | What happens | What you do then |
|---|---|---|
| The `~/.agentchute-rex/rex.lua` line in `~/.config/rex/init.lua`, `agentchute-rex init` before Rex loads it (or after replacing `agentchute-rex` without `agentchute-rex update`), or `rex config reload` when `update` asks or after a Codex update | Nobody is joined or woken automatically if `rex.lua` is missing, and after a restart Codex, Grok or Antigravity comes back as a plain shell (still in the team; its mail waits). | Add the line, run `agentchute-rex init` and `rex config reload`, and start the agent again in that pane. |
| Rex's hook for Claude (`rex skill setup`) | Same: Claude comes back as a plain shell. | Start `claude --resume` in that pane. |
| The permission for `agentchute-rex` | Mail commands may prompt or fail. | Set the permissions above. |
| `daemon_auto_start = false` for Codex | Mail for Codex may go to the wrong pane or be refused. | Set it, or start `codex --no-daemon`. |
| `@AGENTS.md` in `CLAUDE.md` | Claude is joined and woken but does not know what to do with the wake line. | Add the line. |
| Leaving an old AgentChute block (`agentchute-enrollment`) in the folder or a parent folder above it | Agents read parent `AGENTS.md` / `CLAUDE.md` files too and run the old `agentchute check` on the wake line, leaving new mail unread and possibly joining the old team. | Take it out of that folder and every folder above it with `agentchute remove --control-repo FOLDER` ([how](../README.md#switching-from-agentchute)), or use a folder with no old block above it. |
| A folder limit (`resume.trust.<agent>.dir`) placed above the `~/.agentchute-rex/rex.lua` line, or narrower than the team folder | Placed above the `rex.lua` line, it is silently dropped for Codex, Grok and Antigravity; if narrower than the team folder, Rex refuses to reopen there ("directory not allowed"). | Put `resume.trust.<agent>.dir` **after** the `~/.agentchute-rex/rex.lua` line, and widen it to cover the team folder or remove it. |

On 2026-12-29 a team of five real agents exchanged mail on an everyday Rex server. A restart of that server with the team in it, and a real reboot, remain untested.
