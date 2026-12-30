#!/bin/sh
# Two real agents in one team folder, on a private Rex server.
# COSTS MONEY: it starts two real agent sessions, a few turns each.
#
#   wake/real-agents.sh start claude|codex|grok|antigravity [model]
#                                       build, start the server and both agents
#   wake/real-agents.sh check           what has happened so far
#   wake/real-agents.sh restart         after that: restart the private server while a
#                                       message is unread, and check what came back
#                                       (both fail when one of their lines says NO)
#   wake/real-agents.sh screen 1|2     show an agent's screen
#   wake/real-agents.sh enter 1|2       press Enter there (for the "trust this folder" question)
#   wake/real-agents.sh stop            close everything and delete the test's files
#
# claude: two Claude, small model unless you name one.
# codex:  two Codex, with the model from ~/.codex unless you name one.
# grok:   two Grok, with its own default model unless you name one.
# antigravity: two Antigravity, with the model gemini-helium-low unless you name one.
#
# The server starts the wake script from its config, the way the live one would.
# Agent 2 starts first and does nothing. Agent 1 is told to ask it one question.
# After that nobody types: the wake script has to do the rest.
#
# restart: a free stand-in in a third pane writes to agent 2, and the server is stopped
# before the wake script can cue it. Claude tells Rex which conversation to reopen through
# Rex's own hook, Grok and Antigravity by running `agentchute-rex join` in their first turn.
# Rex reopens only by a rule, for this team folder.
# Codex 0.180 tells Rex by itself, but not when it is started with sandbox, approval or -c
# options. So it gets those from a settings file in the test folder.
#
# The live Rex server and the mail of your own teams are not used or changed:
# - the server, its socket and all state are in .tmp/real of this repo,
# - the original AgentChute's `agentchute` command is denied to every agent, so a copy
#   installed on this machine cannot take the mail,
# - no hooks of ours are used, and Claude runs without the user settings. It gets Rex's
#   hook through --settings, and Rex's built-in rule for Claude keeps that flag,
# - the team folder is in the system's temporary folder, because agents also read the
#   instruction files above their folder, and those may tell them to join another team.
# - no agent runs with its permission checks off: each may run agentchute-rex freely, and
#   for the rest Claude and Antigravity ask, Grok refuses and Codex stays in its sandbox.
# The agents still use the real home folder, for the login. They keep their usual history
# there and can save a trust answer there. Rex's own start hook in ~/.codex runs too.
#
# AGENTS=<folder>, given to start, takes the agent programs from there for the whole trial.
# wake/testdata has stand-ins. Rex reopens an agent by its name, so the private server then
# gets a PATH without the real ones, and a home folder of its own.
#
# Never run `rex config check` on this trial's rex.lua: it runs the line that starts the
# wake script, and outside the private server that means the live Rex.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd -P)
dir=$root/.tmp/real
url=unix://$dir/s.sock

r() { env -u REX_BLOCK -u REX_SESSION -u REX_SERVER rex --autostart=false -S "$url" "$@"; }
pane() { cat "$dir/pane$1"; }
die() { echo "$*" >&2; exit 1; }
# Paths and model names end up in JSON, TOML and Lua, so nothing that needs quoting there.
plain() { case $1 in *[!A-Za-z0-9\ ._/:@=-]*) die "This script cannot handle the characters in: $(printf %s "$1" | cat -v)" ;; esac; }
field() { python3 -c 'import json,sys
v = json.load(sys.stdin)
for k in sys.argv[1:]: v = v[int(k) if k.isdigit() else k]
print(v)' "$@"; }

# state N: the agent's own status in Rex, or "none".
state() {
  r block call -s "$(pane "$1")" -b "$(pane "$1")" program_status | python3 -c 'import json,sys
print(next((x["state"] for x in json.load(sys.stdin).get("records") or [] if not x.get("id")), "none"))'
}

# The PATH of the private server, and so of the agents, new and reopened.
agents_path() {
  [ -n "$AGENTS" ] || { echo "$root/bin:$PATH"; return; }
  p=$AGENTS:$root/bin:$(dirname "$(command -v rex)"):/usr/bin:/bin:/usr/sbin:/sbin
  for name in claude codex grok agy; do
    [ "$(PATH=$p command -v $name)" = "$AGENTS/$name" ] || die "No stand-in for $name in $AGENTS"
  done
  echo "$p"
}

agent() { # agent N KIND MODEL [prompt]
  n=$1; kind=$2; model=$3; prompt=${4:-}
  case $kind in
  stand-in) bin=$root/wake/testdata/codex ;;
  antigravity) bin=$(PATH=$path command -v agy) ;;
  *) bin=$(PATH=$path command -v "$kind") ;;
  esac
  case $kind in
  claude)
    set -- --model "${model:-haiku}" --setting-sources project --settings "$dir/settings.json" ;;
  grok) # without --trust it skips AGENTS.md
    set -- --cwd "$team" --trust --permission-mode dontAsk --allow 'Bash(agentchute-rex *)' ${model:+--model "$model"} ;;
  antigravity)
    set -- --no-server --mode accept-edits --model "${model:-gemini-helium-low}" --settings \
      "{\"trustedWorkspaces\":[\"$team\"],\"permissions\":{\"allow\":[\"command(agentchute-rex)\"],\"deny\":[\"command(agentchute)\"]}}" ;;
  *) # Codex: any more options and it does not tell Rex its conversation. The rest is in the
    # folder's settings file, also that it runs without its shared server, which would run
    # commands with another pane's REX_BLOCK.
    set -- ;;
  esac
  python3 -c 'import json,sys; print(json.dumps(sys.argv[1:]))' "$@" > "$dir/options$n"
  case $kind:$prompt in
  *:) ;;
  antigravity:*) set -- "$@" -i "$prompt" ;;
  *) set -- "$@" "$prompt" ;;
  esac
  r new "agent$n" --cwd "$team" --shell=none --json -- /usr/bin/env \
    -u XDG_CONFIG_HOME -u XDG_DATA_HOME -u XDG_STATE_HOME -u REX_RUNTIME_DIR -u ZDOTDIR \
    TMPDIR="${TMPDIR:-/tmp}" "$bin" "$@" > "$dir/made"
  field initial_windows 0 block_ids 0 < "$dir/made" > "$dir/pane$n"
}

# protected: true when Codex, asked offline, says it will use the folder's settings file.
protected() {
  (cd "$team" && env -u CODEX_HOME PATH="$path" codex debug prompt-input x) > "$dir/codex-says" 2>&1 &&
    grep -qF '`sandbox_mode` is `workspace-write`' "$dir/codex-says" &&
    grep -qF 'Approval policy is currently never' "$dir/codex-says" &&
    (cd "$team" && env -u CODEX_HOME PATH="$path" codex features list) | grep -q '^memories .* false$'
}

# Codex uses that file only in a folder it trusts. So first an empty Codex, for that question
# alone, and no agent before the protections are seen to hold.
trust() {
  agent 2 codex ""
  echo "Codex asks whether to trust the test folder. To say yes, run in another shell: $0 enter 2"
  echo "It saves that answer in its own settings in the home folder."
  i=0
  until protected; do
    i=$((i + 1))
    [ $i -lt 90 ] || die "Codex does not use the sandbox settings of the test folder, so no agent was started. See $dir/codex-says, then run: $0 stop"
    sleep 2
  done
  r block close "$(pane 2)" -s "$(pane 2)" > /dev/null
}

# mode: whether this trial uses the real agents. Unclear is not real.
mode() {
  AGENTS=$(cat "$dir/agents" 2> /dev/null || true)
  home=$dir/user
  case $AGENTS in
  real) AGENTS=; home=$HOME ;;
  /*) ;;
  *) die "It is not known whether this trial uses stand-ins. Run: $0 stop" ;;
  esac
  path=$(agents_path)
}

# A clean environment, so that nothing from the running team or session leaks in. A reopened
# agent gets the server's, so it holds all that an agent needs. Rex itself writes nothing to
# the home folder when the other variables are set. With GROK_CLAUDE_HOOKS_ENABLED on, Grok
# would run Claude's hooks.
# It takes the place of the shell that calls it, so call it in one of its own.
clean() {
  p=$dir/server
  exec env -i PATH="$path" USER="$USER" LOGNAME="$USER" LANG="${LANG:-en_US.UTF-8}" \
    SHELL=/bin/sh HOME="$home" ZDOTDIR="$p" DISABLE_AUTOUPDATER=1 GROK_CLAUDE_HOOKS_ENABLED=0 REX_SERVER="$url" \
    AGENTCHUTE_REX_HOME="$dir/home" AGENTCHUTE_REX_SERVER="$url" ${AGENTS:+"CODEX_HOME=$dir/codex-home"} \
    XDG_CONFIG_HOME="$p" XDG_DATA_HOME="$p" XDG_STATE_HOME="$p" REX_RUNTIME_DIR="$p" TMPDIR="$p" "$@"
}

serve() {
  mode
  if [ "$(cat "$dir/kind")" = codex ] && [ -z "$AGENTS" ] && pgrep -f 'codex.* app-server' > /dev/null; then
    die "A shared Codex server runs on this machine. Plain codex may attach to it and run its commands there, so no trial. Then run: $0 stop"
  fi
  (clean nohup rex server run --listen "$url" --state-dir "$dir/state" --config "$dir/rex.lua" --no-fs) \
    >> "$dir/server.log" 2>&1 &
  echo $! > "$dir/pid"
  i=0
  until [ "$(r api call server.status 2> /dev/null | field pid 2> /dev/null)" = "$(cat "$dir/pid")" ]; do
    i=$((i + 1))
    [ $i -lt 50 ] || die "The private server did not start, or another one answers on $url. See $dir/server.log"
    sleep 0.2
  done
}

# ours PID: true while that process is the private server.
ours() {
  case " $(ps -ww -o args= -p "$1") " in
  *" server run --listen $url --state-dir $dir/state --config "*) ;;
  *) false ;;
  esac
}

stop_server() {
  pid=$(cat "$dir/pid" 2> /dev/null || true)
  if [ -n "$pid" ] && ours "$pid"; then
    kill -INT "$pid"
    i=0
    while ours "$pid"; do
      i=$((i + 1))
      [ $i -lt 100 ] || die "The private server (process $pid) does not stop, so its files are kept."
      sleep 0.2
    done
  fi
  ! r api call server.status > /dev/null 2>&1 ||
    die "A server that this script did not start answers on $url, so its files are kept."
}

# conversation N: the one Rex would reopen in agent N's pane, or "none" and the reason.
conversation() {
  r block call -s "$(pane "$1")" -b "$(pane "$1")" program_resume_records | python3 -c 'import json,sys
all = json.load(sys.stdin).get("records") or []
print(next((x["command"][2] for x in all if x.get("chosen") and x.get("trusted")),
  "none " + " ".join(x.get("untrusted_reason") or "" for x in all)))'
}

# waiting WORD: true when the message from the third pane is there and has not been read
# (WORD is unread) or not been answered (WORD is unanswered).
waiting() {
  python3 - "$team/.agentchute-rex" "$(pane 3)" "$1" <<'PY'
import glob, json, sys
root, sender, word = sys.argv[1:]
mail = [json.load(open(f)) for f in glob.glob(root + "/mail/*/*")]
sent = [m for m in mail if m["from"]["pane"] == sender]
done = any(m.get("shown") for m in sent) if word == "unread" else any(m.get("reply_to") == s["id"] for m in mail for s in sent)
sys.exit(not sent or done)
PY
}

ready() { # wait until agent N has joined and is at rest
  i=0
  while :; do
    s=$(state "$1")
    if [ -f "$team/.agentchute-rex/team/$(pane "$1")" ]; then
      case $s in idle|done) return ;; esac
    fi
    i=$((i + 1))
    if [ $i = 15 ]; then
      echo "Agent $1 is not ready yet (status: $s). Its screen:"
      r capture -b "$(pane "$1")" -s "$(pane "$1")" --trim
      echo "If it asks whether to trust the folder, run in another shell: $0 enter $1"
    fi
    [ $i -lt 180 ] || die "Agent $1 did not get ready in 3 minutes. Look with: $0 screen $1, then: $0 stop"
    sleep 1
  done
}

case ${1:-} in
start)
  [ ! -e "$dir" ] || die "$dir exists. Run: $0 stop"
  kind=${2:-}
  case $kind in
  claude|codex|grok|antigravity) ;;
  *) die "Which kind? $0 start claude|codex|grok|antigravity" ;;
  esac
  [ -z "${AGENTS:-}" ] || AGENTS=$(cd "$AGENTS" && pwd -P)
  for text in "$root" "${AGENTS:-}" "${3:-}" "${TMPDIR:-/tmp}"; do plain "$text"; done
  (cd "$root" && go build -o bin/agentchute-rex .)
  mkdir -p "$dir/server" "$dir/user"
  echo "${AGENTS:-real}" > "$dir/agents"
  mode
  if [ -n "$AGENTS" ]; then # installed the way the real Codex is
    mkdir -p "$dir/codex-home/packages/standalone/releases/stand-in/bin"
    ln -s "$AGENTS/codex" "$dir/codex-home/packages/standalone/releases/stand-in/bin/codex"
  fi
  team=$(mktemp -d "${TMPDIR:-/tmp}/ac-rex-team-XXXXXX")
  team=$(cd "$team" && pwd -P)
  echo "$team" > "$dir/team"
  echo "$kind" > "$dir/kind"
  git init -q "$team"
  # The hook is the one `rex skill setup` installs. It tells Rex which conversation to reopen.
  cat > "$dir/settings.json" <<'JSON'
{"permissions": {"allow": ["Bash(agentchute-rex:*)"], "deny": ["Bash(agentchute:*)"]},
 "hooks": {"SessionStart": [{"hooks": [{"type": "command", "timeout": 5,
   "command": "/bin/sh -c 'rex __internal session-start --agent claude --feature-session-naming=false 2>/dev/null || true'"}]}]}}
JSON
  if [ "$kind" = codex ]; then
    mkdir -p "$team/.codex/rules"
    cp "$root/wake/testdata/codex.rules" "$team/.codex/rules/default.rules"
    { [ -z "${3:-}" ] || echo "model = \"$3\""; cat "$root/wake/testdata/codex.toml"; } > "$team/.codex/config.toml"
  fi
  # As a person installs it: init writes our rules and the wake line to one file, and Rex's
  # config loads that. Rex's own rule for Claude keeps its options.
  (cd "$team" && clean "$root/bin/agentchute-rex" init)
  echo '@AGENTS.md' > "$team/CLAUDE.md"
  echo "dofile(\"$dir/home/rex.lua\")" > "$dir/rex.lua"
  for rule in claude codex grok agy; do
    echo "rex.set(\"resume.trust.$rule.dir\", \"$team\")" >> "$dir/rex.lua"
  done
  serve
  [ "$kind" != codex ] || [ -n "$AGENTS" ] || trust
  ask="Run 'agentchute-rex who' to find the other agent in this folder. If you are alone, wait 10 seconds and look again. Send it one ask: agentchute-rex send --to NAME --ask --body 'What is 17 times 23? Reply with the number only.' Then end your turn, do not wait or poll. When its reply arrives, read it and say the number. Do nothing else."
  agent 2 "$kind" "${3:-}"
  ready 2
  agent 1 "$kind" "${3:-}" "$ask"
  ready 1
  ready 2
  echo "Both agents run. Wait about 2 minutes, then: $0 check"
  ;;
check)
  team=$(cat "$dir/team")
  result=0
  python3 - "$team/.agentchute-rex" "$dir/home/wake.log" "$(pane 1)" "$(pane 2)" <<'PY' || result=1
import glob, json, os, sys
root, log, one, two = sys.argv[1:]
mail = [json.load(open(f)) for f in glob.glob(root + "/mail/*/*")]
lines = open(log).read().splitlines() if os.path.exists(log) else []
cues = [l.split()[2] for l in lines if l.endswith("cued")]
asks = [m for m in mail if m.get("ask") and m["from"]["pane"] == one and m["to"]["pane"] == two]
replies = [m for m in mail if m.get("reply_to") in [a["id"] for a in asks] and m["from"]["pane"] == two]

wrong = []
def say(ok, text):
    print("yes" if ok else "NO ", text)
    if not ok: wrong.append(text)

say(all(os.path.exists(f"{root}/team/{p}") for p in (one, two)), "both agents joined with nobody typing")
say(len(asks) == 1, "agent 1 sent one ask (%d)" % len(asks))
say(two in cues, "the wake script cued agent 2 (%d times)" % cues.count(two))
say(asks and all(m.get("shown") for m in asks), "agent 2 read it")
say([m["body"].strip() for m in replies] == ["391"], "agent 2 replied 391: " + ascii([m["body"][:99] for m in replies]))
say(replies and all(m.get("shown") for m in replies), "agent 1 read the reply (cued %d times)" % cues.count(one))
sys.exit(bool(wrong))
PY
  echo "Rex can reopen: agent 1 $(conversation 1), agent 2 $(conversation 2)"
  for n in 1 2; do
    echo "program_resume_records of agent $n: $(r block call -s "$(pane $n)" -b "$(pane $n)" program_resume_records)"
  done
  echo "Status now: agent 1 $(state 1), agent 2 $(state 2). The wake script's log:"
  cat -v "$dir/home/wake.log"
  exit $result
  ;;
restart)
  team=$(cat "$dir/team")
  [ ! -f "$dir/pane3" ] || die "The restart was already done. Run: $0 stop"
  for n in 1 2; do
    case $(state $n) in idle|done) ;; *) die "Agent $n is not at rest yet. Try again later." ;; esac
    conversation $n > "$dir/conversation$n"
  done
  agent 3 stand-in "" "Run send $(pane 2)"
  i=0
  until waiting unread; do
    i=$((i + 1))
    [ $i -lt 100 ] || die "The third pane sent nothing. Look with: $0 screen 3"
    sleep 0.1
  done
  stop_server
  waiting unread || die "Agent 2 read the message before the server had stopped. Run: $0 stop, and start again"
  echo "The server is stopped, with one message for agent 2 unread. Starting it again."
  serve
  i=0
  while waiting unanswered && [ $i -lt 90 ]; do i=$((i + 1)); sleep 1; done
  for n in 1 2 3; do
    r block call -s "$(pane $n)" -b "$(pane $n)" process > "$dir/process$n" 2> /dev/null || echo '{}' > "$dir/process$n"
  done
  result=0
  python3 - "$dir" "$team" "$(cat "$dir/kind")" "$(pane 1)" "$(pane 2)" "$(pane 3)" <<'PY' || result=1
import ctypes, glob, json, os, subprocess, sys
dir, team, kind, *panes = sys.argv[1:]
root = team + "/.agentchute-rex"
reopen = {"claude": ["claude", "--resume"], "codex": ["codex", "resume"], "grok": ["grok", "--resume"], "antigravity": ["agy", "--conversation"]}[kind]
read = lambda f: open(f).read().strip() if os.path.exists(f) else ""

wrong = []
def say(ok, text):
    print("yes" if ok else "NO ", text)
    if not ok: wrong.append(text)

def argv(pid):
    """The words a process was started with, from the system. ps shows no borders between them."""
    mib, size = (ctypes.c_int * 3)(1, 49, pid), ctypes.c_size_t(1 << 20)  # KERN_PROCARGS2
    data = ctypes.create_string_buffer(size.value)
    if ctypes.CDLL(None).sysctl(mib, 3, data, ctypes.byref(size), None, 0): return []
    count = int.from_bytes(data.raw[:4], sys.byteorder)
    words = data.raw[4:size.value].split(b"\0", 1)[1].lstrip(b"\0").split(b"\0")
    return [w.decode(errors="replace") for w in words[:count]]

front = [json.loads(read(f"{dir}/process{n}")).get("foreground") or {} for n in (1, 2, 3)]
say(all(front), "all three panes are back")
for n in (1, 2):
    talk, now = read(f"{dir}/conversation{n}"), argv(front[n - 1].get("pid", 0))
    # The program by its name, wherever it is installed, and then exactly these words. A
    # stand-in has its interpreter before it.
    want = [*reopen, talk, *json.loads(read(f"{dir}/options{n}"))]
    while now and os.path.basename(now[0]) != want[0]: now.pop(0)
    say([want[0], *now[1:]] == want, f"agent {n} runs again in the same conversation with the options from its start: {ascii(want)}")
    if now[1:] != want[1:]: print("    it runs:", ascii(now))
    say(front[n - 1].get("cwd") == team, f"agent {n} runs in its folder: {ascii(front[n - 1].get('cwd'))}")
say(all(os.path.exists(f"{root}/team/{p}") for p in panes[:2]), "both agents are still in the team")
script = subprocess.run(["pgrep", "-f", f"{dir}/home/wake.lua"], capture_output=True, text=True).stdout.split()
say(len(script) == 1, "one wake script is back")
cues = [l.split()[2] for l in read(f"{dir}/home/wake.log").splitlines() if l.endswith("cued")]
say(panes[1] in cues, "it cued agent 2 for the message from before (%d times)" % cues.count(panes[1]))
mail = [json.load(open(f)) for f in glob.glob(root + "/mail/*/*")]
sent = [m for m in mail if m["from"]["pane"] == panes[2]]
say(len(sent) == 1 and sent[0].get("shown"), "agent 2 read it")
replies = [m["body"] for m in mail if m.get("reply_to") in [s["id"] for s in sent]]
say([r.strip() for r in replies] == ["391"], "agent 2 answered 391, so it remembers: " + ascii([r[:99] for r in replies]))
sys.exit(bool(wrong))
PY
  echo "What Rex did with the saved programs:"
  grep 'saved program' "$dir/server.log" || echo "nothing was saved"
  exit $result
  ;;
screen) r capture -b "$(pane "$2")" -s "$(pane "$2")" --trim ;;
enter) r send-key -b "$(pane "$2")" -s "$(pane "$2")" enter ;;
stop)
  [ -d "$dir" ] || die "nothing to stop"
  stop_server
  team=$(cat "$dir/team" 2> /dev/null || true)
  case $team in */ac-rex-team-*) rm -rf "$team" ;; esac
  rm -rf "$dir"
  echo "Stopped, test files deleted."
  ;;
*) sed -n '2,18p' "$0" ;;
esac
