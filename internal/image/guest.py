"""Helpers that run inside the microVM.

hook: PreToolUse hook for AskUserQuestion. Returns the owner's answer if the
      runner has written one, and otherwise defers so the run pauses.
mcp:  a permission tool that refuses every request.
"""
import json
import os
import re
import sys

ANSWERS = os.environ.get("FACTORY_ANSWERS", "/run/factory/answers")


def hook():
    event = json.load(sys.stdin)
    out = {"hookEventName": "PreToolUse", "permissionDecision": "defer"}
    use_id = event.get("tool_use_id", "")
    if re.fullmatch(r"[A-Za-z0-9_-]{1,128}", use_id):
        try:
            with open(os.path.join(ANSWERS, use_id + ".json"), encoding="utf-8") as f:
                answers = json.load(f)
        except FileNotFoundError:
            pass
        else:
            out["permissionDecision"] = "allow"
            out["updatedInput"] = dict(event.get("tool_input", {}), answers=answers)
    print(json.dumps({"hookSpecificOutput": out}))


def mcp():
    refusal = json.dumps({
        "behavior": "deny",
        "message": "Nobody can approve actions here. Choose another way, or ask your owner with AskUserQuestion.",
    })
    for line in sys.stdin:
        msg = json.loads(line)
        if "id" not in msg:
            continue
        method = msg.get("method")
        if method == "initialize":
            result = {
                "protocolVersion": msg["params"].get("protocolVersion", "2025-06-18"),
                "capabilities": {"tools": {}},
                "serverInfo": {"name": "factory", "version": "1"},
            }
        elif method == "tools/list":
            result = {"tools": [{
                "name": "deny",
                "description": "Refuses permission requests.",
                "inputSchema": {"type": "object", "additionalProperties": True},
            }]}
        elif method == "tools/call":
            result = {"content": [{"type": "text", "text": refusal}]}
        else:
            result = {}
        print(json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": result}), flush=True)


if __name__ == "__main__":
    {"hook": hook, "mcp": mcp}[sys.argv[1]]()
