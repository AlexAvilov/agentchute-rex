# Add a remote agent

Work in the team folder on the machine that keeps the mail. Run `agentchute-rex remote --help` for the short recipe. Use a Rex host you trust and control. It must have the Rex filesystem block enabled for setup.

1. Find the session and pane on the host.
   ```sh
   rex -S HOST ls
   rex -S HOST block ls -s SESSION --short=false
   ```
2. If no agent is running in the right folder, start one. Confirm the folder exists first. For a missing folder, `rex run -c` can start the agent in the account home directory. Setup refuses that directory, `/`, and folders overlapping a local team or another remote folder. Quote the remote path to keep your shell from expanding it locally.
   ```sh
   rex -S HOST run -s SESSION -c '/absolute/path/on/host' -- AGENT FLAGS
   ```
   If the host has no session, use `rex -S HOST new NAME -c '/absolute/path/on/host' -- AGENT FLAGS` and look up the new block ID with `rex -S HOST block ls -s NAME --short=false`. The invitation needs the full ID that starts with `block:`.

   Use the [agent's unattended settings](agents.md#permissions-two-ways). Add `--interactive` before `--` if your PATH needs `.zshrc`. Start in the exact folder without worktree or other directory options. Keep the block ID printed by Rex.
3. Invite the pane even when you just started it.
   ```sh
   agentchute-rex remote HOST PANE
   agentchute-rex remote
   ```
   The first command says whether the agent joined, the second lists the folder and its link. Inside any joined agent, `agentchute-rex who` shows the new member with its host. The invitation can install or update `~/.local/bin/agentchute-rex` on the host. It updates `AGENTS.md` in the agent's launch folder, creates a missing `CLAUDE.md` with the import and invites the agent once at rest. If the host's system or processor differs from home, add `--program FILE` to the invitation, with the program for the host: unpack it from the matching file of the [release](https://github.com/AlexAvilov/agentchute-rex/releases) you run at home (`agentchute-rex version` prints it), or run the printed cross-build command in a copy of this repo. Repeat the invitation after an incompatible update.
4. If the agent does not join, inspect `rex -S HOST capture -b PANE` for a trust or permission prompt. Check that the agent can find the installed program on PATH. A login shell can need `export PATH="$HOME/.local/bin:$PATH"` in `~/.zprofile` or `~/.profile`. Restart the agent if needed, then invite it again. Repeating an invitation restores missing instructions and the folder pairing, without copying an unchanged program or inviting an already joined agent a second time. After `leave`, only the agent in that pane can return by running `agentchute-rex join <name>` when a person asks. If you also disconnected its folder, reconnect the folder through another pane first.

Run `agentchute-rex remote` to list folders and link state. After moving the executable at home, run `agentchute-rex wake` from the installed copy to redirect existing links and refresh the watchers. If an update changes the link itself, stop the matching `agentchute-rex link HOST` process at home first, then run `agentchute-rex wake` from the updated copy. `agentchute-rex update` at home leaves remote hosts untouched; repeat `agentchute-rex remote HOST PANE` from the team folder at home (`--program FILE` when the host's system or processor differs) to update a host's program and instructions. Running `agentchute-rex update` in a Rex shell pane on a host updates only that host's program, and a later `agentchute-rex remote HOST PANE` invitation from a home with an older program copies that older program over it.

Disconnect one with `agentchute-rex remote HOST DIR --remove` using the printed host folder. Its members leave. Do this before deleting the team's `.agentchute-rex/` folder. If that folder is already gone, the command still works from the team folder. The program and instruction files remain installed. If the original server is offline or its host ID changed, removal still takes effect at home. The old host can retain the folder entry in `away.json` and its Rex forward. To clear them when that server returns, reconnect the same folder and remove it again while connected. Disconnect all hosts before switching AgentChute off at home.

A host can connect to one home. Read the [trust assumptions, retry rules and limits](../PROTOCOL.md#remote-hosts) before connecting.
