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
- Claude Code reads `AGENTS.md` only if the folder's `CLAUDE.md` has the line `@AGENTS.md`.
- For Claude Code to come back after a restart, Rex's own hook must be installed: `rex skill setup`.
- Start Codex as `codex --no-daemon` and Antigravity as `agy --no-server`, so each pane runs its own commands.

The full steps are in [docs/install.md](docs/install.md).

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
