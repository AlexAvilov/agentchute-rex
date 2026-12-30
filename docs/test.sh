#!/bin/sh
# Offline verification suite for docs/agents-block.md, docs/install.md,
# docs/agents.md, docs/remote.md, PROTOCOL.md, and the bundled Rex trust rules in wake/.
# Rex executes config files during a check. Only load the individual rules.
# The Codex rule uses rex.exec to list versions. Never load the wake start line.

set -eu

for v in $(env | awk -F= '/^AGENTCHUTE_/{print $1}'); do
  unset "$v"
done

REPO_ROOT=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

exec /usr/bin/python3 - "$REPO_ROOT" <<'PY'
import os, shutil, subprocess, sys, tempfile

root = sys.argv[1]

# 1. docs/agents-block.md word count (< 60 words)
block_path = os.path.join(root, "docs", "agents-block.md")
with open(block_path, encoding="utf-8") as fp:
    block_text = fp.read()
words = block_text.split()
assert len(words) < 60, f"docs/agents-block.md has {len(words)} words, want < 60"
for token in ("agentchute-rex join", "[agentchute] check inbox", "agentchute-rex check", "agentchute-rex send --reply-to"):
    assert token in block_text, f"docs/agents-block.md missing {token!r}"
print(f"OK agents-block.md: {len(words)} words (< 60)")

# 2. docs/install.md line count (< 50 lines) and one-line install shape
install_path = os.path.join(root, "docs", "install.md")
with open(install_path, encoding="utf-8") as fp:
    install_text = fp.read()
install_lines = install_text.splitlines()
assert len(install_lines) < 50, f"docs/install.md has {len(install_lines)} lines, want < 50"
assert "/Users/" not in install_text and "/home/" not in install_text, "docs/install.md must not hardcode a home folder"
for token in ("/.agentchute-rex/rex.lua", "pcall(dofile", "agentchute-rex init", "rex config reload"):
    assert token in install_text, f"docs/install.md missing {token!r}"
setup, daily = install_text.split("## Every day", 1)
for token in ("command -v agentchute-rex", "old AgentChute hooks", "create `CLAUDE.md`",
              "@AGENTS.md", "agents.md#permissions-two-ways"):
    assert token in setup, f"first-time instructions missing {token!r}"
assert "trustedWorkspaces" in daily, "missing Antigravity workspace trust instructions"
assert "rex config check" in setup and "live wake script" in setup, "missing config execution warning"
print(f"OK install.md: {len(install_lines)} lines (< 50)")

# 3. docs/agents.md and PROTOCOL.md name rex.lua + wake/antigravity-rule.lua
for rel in ("docs/agents.md", "PROTOCOL.md"):
    with open(os.path.join(root, rel), encoding="utf-8") as fp:
        text = fp.read()
    for token in ("/.agentchute-rex/rex.lua", "wake/antigravity-rule.lua"):
        assert token in text, f"{rel} missing {token!r}"
    assert "five real agents" in text and "remain untested" in text, f"{rel} missing the real-team result"
    if rel == "docs/agents.md":
        assert "## Permissions: two ways" in text, "install.md permissions link has no target"
print("OK docs/agents.md and PROTOCOL.md checks")

with open(os.path.join(root, "docs", "remote.md"), encoding="utf-8") as fp:
    remote = fp.read()
for token in ("rex -S HOST ls", "rex -S HOST new NAME -c", "rex -S HOST run -s SESSION",
              "Confirm the folder exists", "agentchute-rex remote HOST PANE", "--program FILE",
              "capture -b PANE", "join <name>", "HOST DIR --remove", "away.json",
              "agentchute-rex link HOST", "agentchute-rex wake", "../PROTOCOL.md#remote-hosts"):
    assert token in remote, f"docs/remote.md missing {token!r}"
assert "(remote.md)" in install_text and "agentchute-rex link" in install_text and "link-[^/]+" in install_text
assert "### Remote hosts" in text
print("OK remote setup, removal and recovery instructions")

# 4. Validate all three Rex trust rules offline with `rex config check` (missing rule must fail)
rex_bin = shutil.which("rex")
assert rex_bin, "rex binary not found on PATH"
rules = (
    ("wake/antigravity-rule.lua", "agy"),
    ("wake/codex-rule.lua", "codex"),
    ("wake/grok-rule.lua", "grok"),
)
bundled_parts = []
for rel, expect in rules:
    rule_path = os.path.join(root, rel)
    assert os.path.isfile(rule_path), f"missing required Rex rule file: {rel}"
    with open(rule_path, encoding="utf-8") as fp:
        bundled_parts.append(fp.read())
    chk = subprocess.run([rex_bin, "config", "check", rule_path], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    assert chk.returncode == 0, f"rex config check {rel} failed ({chk.returncode}):\n{chk.stdout}\n{chk.stderr}"
    assert expect in chk.stdout, f"rex config check {rel} missing {expect!r}:\n{chk.stdout}"
    print(f"OK rex config check: {rel}")

# 5. Validate the one-line init.lua loader offline (rules only, no wake start)
with tempfile.TemporaryDirectory() as tmp:
    bundle_path = os.path.join(tmp, "rules-only.lua")
    with open(bundle_path, "w", encoding="utf-8") as fp:
        fp.write("\n".join(bundled_parts) + "\n")

    loader_ok = os.path.join(tmp, "init-ok.lua")
    with open(loader_ok, "w", encoding="utf-8") as fp:
        fp.write(f'local ok, err = pcall(dofile, {bundle_path!r}); if not ok then print(err) end\n')
    chk = subprocess.run([rex_bin, "config", "check", loader_ok], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    assert chk.returncode == 0, f"rex config check loader (valid) failed ({chk.returncode}):\n{chk.stdout}\n{chk.stderr}"
    for _, expect in rules:
        assert expect in chk.stdout, f"bundled loader missing {expect!r}:\n{chk.stdout}"

    missing_path = os.path.join(tmp, "missing-rex.lua")
    loader_missing = os.path.join(tmp, "init-missing.lua")
    with open(loader_missing, "w", encoding="utf-8") as fp:
        fp.write(f'local ok, err = pcall(dofile, {missing_path!r}); if not ok then print(err) end\n')
    chk = subprocess.run([rex_bin, "config", "check", loader_missing], stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    assert chk.returncode == 0, f"rex config check loader (missing) failed ({chk.returncode}):\n{chk.stdout}\n{chk.stderr}"
    assert "missing-rex.lua" in chk.stdout, f"loader did not print missing-file error:\n{chk.stdout}"
print("OK one-line init.lua loader checks (valid + missing)")

print("ALL DOC AND RULE CHECKS PASSED")
PY
