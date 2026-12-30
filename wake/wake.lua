-- The wake script. One per Rex server, started by `agentchute-rex wake`, see wake.go.
-- It asks the program which panes have something to read, looks at each pane in Rex,
-- and types one fixed line into those whose agent is at rest. It also has agents join
-- that were started in a team folder. PROTOCOL.md, "The wake script".

local host    = rex.args.host
local invite  = rex.args.invite
local program = assert(rex.args.program, "pass program=<path of agentchute-rex>")
local id      = invite or assert(rex.args.id, "pass id=<ID of this start>")
local token   = invite or assert(rex.args.token, "pass token=<file with the ID of the newest start>")
local every   = tonumber(rex.args.every) or 5    -- seconds between two looks
local gap     = tonumber(rex.args.gap) or 60     -- seconds between two cues to one pane
local all     = tonumber(rex.args.all) or 60     -- seconds between two looks at every pane
local settle  = tonumber(rex.args.settle) or 0.3 -- seconds between the paste and Enter

local LINE     = invite and "[agentchute] run agentchute-rex join and do what it prints" or "[agentchute] check inbox"

-- rex.exec runs here even when the script looks at another server.
local function command(action, arg)
  local argv = host and { program, "look", host, action, arg } or { program, action, arg }
  if invite then table.insert(argv, rex.args.provider) end
  return rex.exec(argv, { timeout = 20 })
end
local TERMINAL = "com.superlogical.terminal."

-- The names the agents give themselves in their Rex status.
local AGENTS = { ["claude-code"] = true, codex = true, antigravity = true, grok = true }

local pending    = {} -- pane -> next allowed cue and whether the count failed
local said       = {} -- pane -> last reason for waiting, so the log has one line per change

-- The lock passes to a replacement only when this script exits. Keep pending
-- deadlines across that handoff, including the longer wait after a failed count.
local deadlines = token .. ".wait"
local saved = not invite and io.open(deadlines)
local read_error
if saved then
  local now = os.time()
  -- Opening a directory may succeed but reading it raises an error.
  local ok, err = pcall(function()
    for line in saved:lines() do
      local pane, until_time, failed = line:match("^(block:[%w%-]+) (%d+) ([01])$")
      local at = tonumber(until_time)
      if pane and at and at > now and at <= now + 3600 then
        pending[pane] = { at = at, failed = failed == "1" }
      end
    end
  end)
  saved:close()
  if not ok then read_error = err end
end

local function set_wait(pane, until_time, failed)
  pending[pane] = until_time and { at = until_time, failed = failed }
  local temp = deadlines .. ".tmp"
  local file, err = io.open(temp, "w")
  if not file then return print("cannot save wake deadlines", err) end
  for block, wait in pairs(pending) do
    if wait.at > os.time() then
      file:write(block, " ", tostring(wait.at), wait.failed and " 1\n" or " 0\n")
    end
  end
  if not file:close() or not os.rename(temp, deadlines) then print("cannot replace wake deadlines") end
end

local function log(pane, text)
  if said[pane] == text then return end
  said[pane] = text
  print(os.date("%Y-%m-%d %H:%M:%S"), pane, text)
end

-- A tab can move between sessions, so the session is looked up every time.
local function session_of(pane)
  local r, err = rex.call("target.resolve", { kinds = { "session" }, queries = { pane } })
  local hit = r and r.results and r.results[1]
  if not hit then return nil, err or "no answer from Rex" end
  if not hit.target then return nil, "pane not found" end
  local sid = hit.target.session_id
  local ok, attach_err = rex.call("session.attach", { session_id = sid })
  if not ok then return nil, attach_err end
  return sid
end

-- A Claude Code whose turn has ended while commands it started still run in the background
-- keeps a "working" record for each of them, and its input box is at rest. Its own record
-- then says one of two things (both seen with a real one, 2026-12-29): "done" or "idle"
-- when the turn was started by a typed line, or "working" with a text like
-- "1 shell still running", "2 shells still running" or "1 shell, 1 monitor still running".
-- In a turn the text is the step it is on, and a new turn clears it at once. A text with a
-- word that is not known here is a reason to wait.
local BACKGROUND = { shell = true, shells = true, monitor = true, monitors = true }

local function waits_text(msg)
  local list = (msg or ""):match("^(.+) still running$")
  if not list then return false end
  for part in (list .. ", "):gmatch("(.-), ") do
    if not BACKGROUND[part:match("^%d+ (%a+)$") or ""] then return false end
  end
  return true
end

-- True for the own record of a Claude Code that only waits for what runs in the background.
local function parked(root)
  if root.app ~= "claude-code" then return false end
  return root.state == "idle" or root.state == "done"
    or (root.state == "working" and waits_text(root.msg))
end

-- True when the status in the pane says that an agent is at rest. Anything unclear is a
-- reason to wait. Any program can print such a status, so this alone is not enough to type.
local function at_rest(sid, pane, pid)
  local at = { session_id = sid, block_id = pane, args = {} }
  local status, err = rex.call(TERMINAL .. "program_status", at)
  if not status then return false, err end
  local process, perr = rex.call(TERMINAL .. "process", at)
  if not process then return false, perr end

  -- own: records without an ID, one per program that reports. helpers: records with an ID
  -- that work, which are helpers and background commands.
  local root
  local own, own_working, helpers = 0, 0, 0
  for _, record in ipairs(status.records or {}) do
    if record.state == "blocked" or record.state == "error" then return false, record.state end
    if not record.id or record.id == "" then
      root, own = record, own + 1
      if record.state == "working" then own_working = own_working + 1 end
    elseif record.state == "working" then
      helpers = helpers + 1
    end
  end
  -- Any record that works is a reason to wait. The one exception is the picture above, and
  -- only when no other program in the pane reports anything.
  if own_working + helpers > 0 and not (root and own == 1 and helpers > 0 and parked(root)) then
    return false, "working"
  end
  if not root then return false, "no status of its own" end
  if root.state ~= "idle" and root.state ~= "done" and root.state ~= "working" then
    return false, "state " .. tostring(root.state)
  end
  if not AGENTS[root.app or ""] then return false, "not a known agent" end

  local front, owner = process.foreground, root.owner
  if not front or not owner or front.pid ~= owner.pid then
    return false, "status is not from the program in front"
  end
  if invite and root.app ~= rex.args.app then return false, "agent changed" end
  if pid and front.pid ~= pid then return false, "another program came in front" end
  return true
end

-- The session and the process to type into, or nil and the reason to wait. The program says
-- whether the agent that joined is in front and still has something to read. That takes a
-- moment, so Rex is asked again after it, and before it to spare a busy pane the call.
local function may_type(pane)
  local sid, err = session_of(pane)
  if not sid then return nil, err end
  local intended = invite and tonumber(rex.args.pid)
  local ok, why = at_rest(sid, pane, intended)
  if not ok then return nil, why end
  local r, exec_err = command("ready", pane)
  local pid = r and r.ok and tonumber(r.stdout:match("^(%d+)%s*$"))
  if not pid then return nil, "ready failed: " .. tostring(exec_err or (r and r.stderr)) end
  if intended and intended ~= pid then return nil, "agent changed" end
  if pid <= 1 then return nil, "not the agent that joined, or nothing to read" end
  ok, why = at_rest(sid, pane, pid)
  if not ok then return nil, why end
  return sid, pid
end

local function send(sid, pane, event)
  return rex.call("block.event", { session_id = sid, block_id = pane, event = event })
end

local function cue(pane, sid, pid)
  if not sid then sid, pid = may_type(pane) end
  if not sid then return log(pane, "waiting: " .. pid) end

  -- From here on the pane may hold our text, so it counts as an attempt.
  -- After a stop halfway the next cue pastes again. A doubled line is harmless.
  if not invite then set_wait(pane, os.time() + gap) end
  local pasted, paste_err = send(sid, pane, { type = "paste", payload = { text = LINE } })
  if not pasted then return log(pane, "paste failed: " .. tostring(paste_err)) end
  rex.sleep(settle)
  local now, same = may_type(pane)
  if not now then return log(pane, "stopped before Enter: " .. same) end
  if same ~= pid then return log(pane, "stopped before Enter: another agent came in front") end
  local entered, enter_err = send(now, pane, { type = "key", payload = { key = "enter", action = "press" } })
  if not entered then return log(pane, "Enter failed: " .. tostring(enter_err)) end

  if invite then return true end
  said[pane] = nil
  log(pane, "cued")
  local r = command("cued", pane)
  if not r or not r.ok then
    -- Without the count the three-cue stop cannot work, so go slow instead.
    set_wait(pane, os.time() + 3600, true)
    log(pane, "could not record the cue, next try in an hour")
  end
end

-- One attempt only. The program waits for a join after this script ends.
if invite then
  local stop = os.time() + 60
  repeat
    local status, err = rex.call("server.status")
    if not status then print("cannot check Rex server status: " .. tostring(err)) os.exit(1) end
    if status.host_id ~= rex.args.hostid then print("Rex host_id changed, check the host label") os.exit(1) end
    local sid, pid = may_type(invite)
    if sid then os.exit(cue(invite, sid, pid) and 0 or 22) end
    rex.sleep(0.5)
  until os.time() >= stop
  os.exit(21)
end

-- Nothing else has an agent join that was started empty. The program decides whether the
-- pane may join.
local rested = {} -- panes whose agent came to rest since the last look

local function adopt()
  local due = rested
  rested = {}
  for pane in pairs(due) do
    local sid = session_of(pane)
    if sid and at_rest(sid, pane) then
      local r = rex.exec({ program, "adopt", pane }, { timeout = 20 })
      local text = (r and (r.ok and r.stdout or r.stderr) or "failed"):gsub("%s+$", "")
      if text ~= "" then log(pane, "adopt: " .. text) end
    end
  end
end

-- For agents that came to rest before this script started. Again every minute, because Rex
-- sends no event from a session that was opened while this script was busy. It also finds
-- agents that were waiting in a folder before it became a team, and asks again for those
-- the program could not have join.
local function note_all()
  for _, session in ipairs((rex.call("session.list") or {}).sessions or {}) do
    local at = { session_id = session.session_id }
    local r = rex.call("session.attach", at) and rex.call("session.list_blocks", at)
    for _, block in ipairs(r and r.blocks or {}) do rested[block.block_id] = true end
  end
end

local next_all = 0

-- A newer start wants to take over. It waits until this script has ended.
local function replaced()
  local file = io.open(token)
  local newest = file and file:read("*l")
  if file then file:close() end
  return newest and newest ~= id
end

local missed_starts, missed_looks = 0, 0
local function look()
  if replaced() then
    print("a newer wake script takes over")
    os.exit(0)
  end
  if host then
    local status = rex.call("server.status")
    if not status or status.host_id ~= rex.args.hostid then
      missed_looks = missed_looks + 1
      if missed_looks >= 3 then print("remote Rex unavailable or changed") os.exit(1) end
      return
    end
    missed_looks = 0
  else
    if os.time() >= next_all then
      next_all = os.time() + all
      note_all()
    end
    adopt()
  end
  local r, err = command("scan", "--json")
  -- Only a command that never started has no result. A nonzero exit
  -- or timeout still means we have a runnable program.
  if not r then
    missed_starts = missed_starts + 1
    log("scan", "failed: " .. tostring(err))
    if missed_starts >= 3 then
      print("cannot start " .. program .. " after three attempts, stopping for the next join or send")
      os.exit(1)
    end
    return
  end
  missed_starts = 0
  if not r.ok then return log("scan", "failed: " .. tostring(r.stderr)) end
  local list, bad = rex.json.decode(r.stdout)
  if type(list) ~= "table" then return log("scan", "unreadable: " .. tostring(bad)) end
  if r.stderr and r.stderr ~= "" then log("scan", r.stderr) else said["scan"] = nil end
  for _, item in ipairs(list) do
    local wait = pending[item.pane]
    if not wait or os.time() >= wait.at then cue(item.pane) end
  end
end

-- Only note it here. Every look runs on the timer, because the program drops a pane that
-- is missing in two looks in a row, and a tab being moved is missing for a moment.
rex.on("terminal.program_status_changed", function(ctx, ev)
  local pane, record = ctx.block_id, ev.record or {}
  local state = record.state
  local own = not record.id or record.id == ""
  local waits = own and state == "working" and record.app == "claude-code" and waits_text(record.msg)
  if not host and (state == "idle" or state == "done" or waits) then rested[pane] = true end
  -- The gap is for an agent that does not react. One that works has, so mail that comes
  -- in during its turn need not wait for the gap. The hour for a lost count stays. A
  -- background command that reports, or the text of an agent that waits for one, is no
  -- reaction.
  if own and state == "working" and not waits and pending[pane] and not pending[pane].failed then
    set_wait(pane, nil)
  end
end)

local address = ""
for _, listener in ipairs((rex.call("server.status") or {}).listeners or {}) do
  if listener.primary then address = listener.endpoint end
end
print("watching " .. id .. " " .. address) -- `agentchute-rex wake` reads this
if read_error then print("cannot read wake deadlines", read_error) end
look()
rex.every(every, look)
