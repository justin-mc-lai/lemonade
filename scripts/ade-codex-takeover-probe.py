#!/usr/bin/env python3
"""Real Codex app-server driver-level takeover probe.

It starts a native thread, sends a turn, closes the app-server connection
(stop), re-attaches with thread/resume, and continues the same thread with a
second turn. No fake CLI, no private storage access, no credentials.
"""
import json
import os
import queue
import re
import subprocess
import sys
import threading
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "docs/app/verification/ade-agent-hosting/takeover-codex-app-server.json"
CODEX = os.environ.get("LEMONADE_CODEX_BIN", "codex")
CWD = os.environ.get("LEMONADE_TAKEOVER_CWD", str(ROOT))
TIMEOUT = 60
EMAIL = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")


def redact(text):
    text = text.replace(str(Path.home()), "<HOME>")
    return EMAIL.sub("<email>", text)


class Proc:
    def __init__(self):
        self.p = subprocess.Popen([CODEX, "app-server", "--listen", "stdio://"],
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  stderr=subprocess.PIPE, text=True, bufsize=1)
        self.q = queue.Queue()
        self.errq = queue.Queue()
        threading.Thread(target=self._read, daemon=True).start()
        threading.Thread(target=self._err, daemon=True).start()
        self.n = 0

    def _read(self):
        for line in self.p.stdout:
            self.q.put(line)
        self.q.put(None)

    def _err(self):
        for line in self.p.stderr:
            self.errq.put(line)

    def send(self, obj):
        self.p.stdin.write(json.dumps(obj) + "\n")
        self.p.stdin.flush()

    def call(self, method, params, timeout=TIMEOUT):
        self.n += 1
        rid = self.n
        self.send({"jsonrpc": "2.0", "id": rid, "method": method, "params": params})
        deadline = time.time() + timeout
        while time.time() < deadline:
            try:
                line = self.q.get(timeout=max(0.1, deadline - time.time()))
            except queue.Empty:
                break
            if line is None:
                break
            try:
                msg = json.loads(line)
            except json.JSONDecodeError:
                continue
            if msg.get("id") == rid:
                return msg
        raise TimeoutError(method)

    def wait_turn_complete(self, turn_id, timeout=TIMEOUT):
        deadline = time.time() + timeout
        text = ""
        while time.time() < deadline:
            try:
                line = self.q.get(timeout=max(0.1, deadline - time.time()))
            except queue.Empty:
                break
            if line is None:
                break
            try:
                msg = json.loads(line)
            except json.JSONDecodeError:
                continue
            if msg.get("method") in ("item/agentMessage/delta", "item/completed"):
                params = msg.get("params") or {}
                delta = params.get("delta") or ""
                item = params.get("item") or {}
                if delta:
                    text += delta
                elif item.get("type") == "agentMessage" and item.get("text"):
                    text = item["text"]
            if msg.get("method") == "turn/completed":
                turn = (msg.get("params") or {}).get("turn") or {}
                if turn.get("id") == turn_id:
                    for it in turn.get("items") or []:
                        if it.get("type") == "agentMessage" and it.get("text"):
                            text = it["text"]
                    return {"completed": True, "status": turn.get("status"), "assistant": text}
        return {"completed": False, "assistant": text}

    def close(self):
        try:
            if self.p.poll() is None:
                self.p.kill()
        finally:
            try:
                self.p.wait(timeout=3)
            except Exception:
                pass


def init(proc):
    res = proc.call("initialize", {"clientInfo": {"name": "lemonade-takeover-probe", "version": "1.0.0"},
                                   "capabilities": {"experimentalApi": True}})
    if "error" in res:
        raise RuntimeError("initialize failed: " + json.dumps(res)[:500])
    proc.send({"jsonrpc": "2.0", "method": "initialized", "params": {}})
    return res


def start_turn(proc, thread_id, text):
    res = proc.call("turn/start", {"threadId": thread_id,
                                   "input": [{"type": "text", "text": text}]})
    if "error" in res:
        raise RuntimeError("turn/start failed: " + json.dumps(res)[:500])
    turn = (res.get("result") or {}).get("turn") or {}
    return turn.get("id"), proc.wait_turn_complete(turn.get("id"))


def main():
    result = {"schema_version": 1, "driver": "codex-app-server", "cli": CODEX,
              "cwd": redact(CWD), "collected_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
              "fixture": False, "note": "Real local Codex app-server; no fake CLI or private storage access."}
    try:
        version = subprocess.run([CODEX, "--version"], capture_output=True, text=True, timeout=8)
        result["version"] = version.stdout.strip() or version.stderr.strip()
        old = Proc()
        init(old)
        started = old.call("thread/start", {"cwd": CWD, "approvalPolicy": "on-request",
                                             "approvalsReviewer": "user", "sandbox": "read-only"})
        if "error" in started:
            raise RuntimeError("thread/start failed: " + json.dumps(started)[:500])
        thread_id = ((started.get("result") or {}).get("thread") or {}).get("id")
        model = (started.get("result") or {}).get("model")
        if not thread_id:
            raise RuntimeError("no thread id")
        turn1, outcome1 = start_turn(old, thread_id, "只回复 TAKEOVER_BEFORE，不要调用工具。")
        result["old_incarnation"] = {"thread_id": thread_id, "model": model, "turn_id": turn1,
                                     "outcome": outcome1}
        old.close()

        new = Proc()
        init(new)
        resumed = new.call("thread/resume", {"threadId": thread_id, "cwd": CWD,
                                             "approvalPolicy": "on-request", "approvalsReviewer": "user",
                                             "sandbox": "read-only"})
        if "error" in resumed:
            raise RuntimeError("thread/resume failed: " + json.dumps(resumed)[:500])
        resumed_id = ((resumed.get("result") or {}).get("thread") or {}).get("id")
        turn2, outcome2 = start_turn(new, thread_id, "只回复 TAKEOVER_AFTER，不要调用工具。")
        result["new_incarnation"] = {"thread_id": resumed_id, "model": (resumed.get("result") or {}).get("model"),
                                     "turn_id": turn2, "outcome": outcome2,
                                     "same_native_thread": resumed_id == thread_id}
        result["pass"] = bool(turn1 and turn2 and turn1 != turn2 and resumed_id == thread_id
                              and outcome1.get("completed") and outcome2.get("completed"))
        new.close()
    except Exception as exc:
        result["pass"] = False
        result["blocked"] = {"type": type(exc).__name__, "detail": redact(str(exc))[:1000]}
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({"pass": result.get("pass"), "blocked": result.get("blocked"),
                      "thread": result.get("old_incarnation", {}).get("thread_id"),
                      "turn1": result.get("old_incarnation", {}).get("turn_id"),
                      "turn2": result.get("new_incarnation", {}).get("turn_id")}, ensure_ascii=False, indent=2))
    return 0 if result.get("pass") else 2


if __name__ == "__main__":
    sys.exit(main())
