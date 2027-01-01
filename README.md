# agentchute-rex

Mail between coding agents that run in the [Rex](https://www.superlogical.com/rex) terminal.

![Five agents in Rex panes writing to each other through agentchute-rex](docs/demo.gif)

Start Claude Code, Codex, Grok or Antigravity in panes of one folder. They become a team by themselves, write to each other, and are woken when mail arrives. After starting them (and answering each agent's own question whether to trust a new folder) you type nothing.

> We try our best to deliver, read and reply. That is about all of it.

## Rex only

This is a variant of [AgentChute](https://github.com/AlexAvilov/agentchute) for [Rex](https://www.superlogical.com/rex) and for nothing else. It does not work in any other terminal. It is small because most of the work is handed to Rex:

| Rex does | agentchute-rex does |
|---|---|
| Starts the agents and keeps their terminals | Keeps the mail in one folder per team |
| Gives every pane a unique address | A few commands: `init`, `join`, `leave`, `send`, `check`, `who`, `nudge`, `remote` |
| Shows the state each agent reports: idle, working or blocked | One short script, run by Rex, that types `[agentchute] check inbox` into a resting agent with new mail |
| Shows each agent's name in its side panel | Picks that name: model and effort, like `opus-xhigh` |
| Restores panes after a restart and can reopen the agents in them | Three small rules that tell Rex how to reopen Codex, Grok and Antigravity |
| Connects to your other machines | Lets an agent there join a team here, over Rex's own connection |

No wrapper around the agents, no hooks of its own, and nothing for you to keep running: Rex starts the script.

## Install

Coming from AgentChute? Do [Switching from AgentChute](#switching-from-agentchute) first.

You need [Rex](https://www.superlogical.com/rex) and at least one of the four agents, on macOS or Linux. Windows is not supported.

```sh
curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute-rex/main/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"   # put this in your shell startup file too
cd /path/to/your/project
agentchute-rex init
```

The script puts the newest release (64-bit Intel or ARM) into `~/.local/bin`; `agentchute-rex version` prints which one. To build it yourself instead, with Go 1.25 or newer, run `mkdir -p ~/.local/bin ~/.config/rex && go build -o ~/.local/bin/agentchute-rex .` in a copy of this repo.

Add this line to `~/.config/rex/init.lua` and run `rex config reload`:

```lua
local ok, err = pcall(dofile, os.getenv("HOME") .. "/.agentchute-rex/rex.lua"); if not ok then print(err) end
```

Then start your agents in that folder. Four things to know before you do:

- Each agent must be allowed to run `agentchute-rex` without asking you. [How to allow it](docs/agents.md#permissions-two-ways).
- For Claude Code, put the line `@AGENTS.md` in the folder's `CLAUDE.md`. By default Claude Code 2.1.277 and newer reads `AGENTS.md` by itself only if no `CLAUDE.md`, `.claude/CLAUDE.md` or `CLAUDE.local.md` exists in the folder or above it (your own `~/.claude/CLAUDE.md` does not count). `init` warns when it sees one in the way.
- For Claude Code to come back after a restart, Rex's own hook must be installed: `rex skill setup`.
- Start Codex as `codex --no-daemon` and Antigravity as `agy --no-server`, so each pane runs its own commands.

Later, run `agentchute-rex update` yourself in a Rex shell pane to install the newest release and refresh your team folders and `rex.lua`. The full steps are in [docs/install.md](docs/install.md).

## Switching from AgentChute

Take classic [AgentChute](https://github.com/AlexAvilov/agentchute) out before you run `agentchute-rex init`. It wakes agents with the same `[agentchute] check inbox` line, but its instructions send them to its own inbox. Agents also read the instructions in the folders above, so clean those too.

In a normal terminal, not inside an agent:

```sh
# first classic 1.9.3 or newer: older ones cannot remove themselves. Ignore its advice to run "agentchute setup"
curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute/main/install.sh | sh -s -- --no-setup
agentchute uninstall --dry-run            # changes nothing, shows which folders have it
agentchute remove --control-repo FOLDER   # once for each of those folders
agentchute uninstall                      # last, the program itself
```

If `agentchute` is not found, open a new terminal. `remove` and `uninstall` show their plan and ask first. `remove` stops the classic agents of that folder, `uninstall` all classic agents on this machine. Unread mail stays on disk. The dry run searches your home folder four levels deep; for a folder elsewhere, run `remove` with its path. Our install script takes a quicker look of its own and prints the `remove` line for up to 20 folders it finds.

If you use Claude Code, check afterwards that the folder has a `CLAUDE.md` with the line `@AGENTS.md`. `remove` deletes the file when classic's text was all it held, and with a `CLAUDE.md` that stays without that line Claude may skip `AGENTS.md`.

[More about both commands](https://github.com/AlexAvilov/agentchute#uninstall).

## Read more

- [docs/install.md](docs/install.md): setup, daily use, switching it off
- [docs/agents.md](docs/agents.md): what each agent needs
- [docs/remote.md](docs/remote.md): adding an agent on another machine
- [PROTOCOL.md](PROTOCOL.md): how it works, and its limits

## Status

Early. Mail is best effort: a message can be lost, and the sender follows up. Tried with Rex 1.0.1 on macOS, with one Linux machine as a remote host.

## Who built it

One person and five AI coding agents, coordinating through agentchute-rex itself. See [CONTRIBUTORS.md](CONTRIBUTORS.md).

## License

[MIT](LICENSE)
