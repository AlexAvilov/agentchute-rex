-- Rex reopens Codex in its conversation with the options it was started with.
-- Rex's own rule reopens it as a bare `codex resume <id>`. That loses --no-daemon. Unless
-- the shared server is off in Codex's settings, Codex then runs its commands with the
-- identity of another pane.
-- A Codex started with an option that is not listed here is not reopened.
-- This rule only applies if Codex reports a conversation. Codex 0.180 skips
-- its report with sandbox, approval, bypass or -c options on the command line.

-- Codex reports the full path of its program, and Rex 1.0.1 trusts only a path that the rule
-- names. The path has the version in it, so the installed ones are looked up when Rex loads
-- this. After a Codex update, `rex config reload` finds the new one.
local programs = { "codex" }
local found = rex.exec({ "/bin/sh", "-c",
  'ls -d "${CODEX_HOME:-$HOME/.codex}"/packages/standalone/releases/*/bin/codex' }, { timeout = 5 })
for path in (found and found.stdout or ""):gmatch("[^\n]+") do programs[#programs + 1] = path end

rex.set("resume.trust.codex", {
  command = { programs, "resume", rex.match.uuid },
  env = { CODEX_HOME = "keep" },
  flags = {
    ["--dangerously-bypass-approvals-and-sandbox"] = "keep",
    ["--dangerously-bypass-hook-trust"] = "keep",
    ["--remote"] = { "keep", values = 1 },
    ["--remote-auth-token-env"] = { "keep", values = 1 },
    ["--cloud"] = "keep",
    ["--env"] = { "keep", values = 1 },
    ["--yolo"] = "keep",
    ["--approve-for-me"] = "keep",
    ["--no-daemon"] = "keep",
    ["--no-alt-screen"] = "keep",
    ["--search"] = "keep",
    ["--strict-config"] = "keep",
    ["--oss"] = "keep",
    ["--local-provider"] = { "keep", values = 1 },
    ["--add-dir"] = { "keep", values = 1 },
    ["--enable"] = { "keep", values = 1 },
    ["--disable"] = { "keep", values = 1 },
    ["-c"] = { "keep", values = 1 },
    ["--config"] = { "keep", values = 1 },
    ["-m"] = { "keep", values = 1 },
    ["--model"] = { "keep", values = 1 },
    ["-p"] = { "keep", values = 1 },
    ["--profile"] = { "keep", values = 1 },
    ["-s"] = { "keep", values = 1 },
    ["--sandbox"] = { "keep", values = 1 },
    ["-a"] = { "keep", values = 1 },
    ["--ask-for-approval"] = { "keep", values = 1 },
    -- Rex reopens it in its folder. Once more from there, a relative one leads elsewhere.
    ["-C"] = { "drop", values = 1 },
    ["--cd"] = { "drop", values = 1 },
    -- Reuse the reported checkout instead of requesting another worktree.
    ["--worktree"] = "drop",
    -- These pick a conversation or belong to the first prompt.
    ["--last"] = "drop",
    ["--all"] = "drop",
    ["--include-non-interactive"] = "drop",
    ["-i"] = { "drop", values = "many" },
    ["--image"] = { "drop", values = "many" },
  },
  except = { "exec", "e", "review" },
})
