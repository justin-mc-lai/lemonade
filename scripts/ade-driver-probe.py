#!/usr/bin/env python3
"""Read-only baseline probe for the local Agent CLIs used by lemonade.

This script only runs official CLI version/auth/protocol handshake commands.
It never reads CLI credential files, SQLite databases or private storage, and
redacts the local home directory and token/email-like strings before writing
evidence. Output is a JSON document under docs/app/verification/.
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
OUT = ROOT / "docs/app/verification/ade-agent-hosting/cli-baseline.json"
HOME = str(Path.home())

EMAIL_RE = re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}")
TOKEN_RE = re.compile(r"(?i)(bearer\s+)[A-Za-z0-9._-]+|\bsk-[A-Za-z0-9_-]{8,}")


def redact(text: str) -> str:
    text = text.replace(HOME, "<HOME>")
    text = EMAIL_RE.sub("<email>", text)
    text = TOKEN_RE.sub("<redacted>", text)
    return text


def run_cmd(args, timeout=8, env=None):
    started = time.time()
    try:
        p = subprocess.run(args, capture_output=True, text=True, timeout=timeout, env=env)
        return {
            "command": " ".join(args),
            "returncode": p.returncode,
            "stdout": redact(p.stdout[:20000]),
            "stderr": redact(p.stderr[:8000]),
            "duration_ms": int((time.time() - started) * 1000),
        }
    except FileNotFoundError:
        return {"command": " ".join(args), "error": "not_found", "duration_ms": int((time.time() - started) * 1000)}
    except subprocess.TimeoutExpired:
        return {"command": " ".join(args), "error": "timeout", "duration_ms": int((time.time() - started) * 1000)}


class LineProc:
    def __init__(self, args, timeout=8):
        self.args = args
        self.p = subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                  stderr=subprocess.PIPE, text=True, bufsize=1)
        self.q = queue.Queue()
        self.stderr_lines = []
        self.t = threading.Thread(target=self._read, daemon=True)
        self.t.start()
        self.te = threading.Thread(target=self._read_err, daemon=True)
        self.te.start()
        self.timeout = timeout

    def _read(self):
        assert self.p.stdout is not None
        for line in self.p.stdout:
            self.q.put(line)
        self.q.put(None)

    def _read_err(self):
        assert self.p.stderr is not None
        for line in self.p.stderr:
            if len(self.stderr_lines) < 50:
                self.stderr_lines.append(line)

    def send(self, obj):
        assert self.p.stdin is not None
        self.p.stdin.write(json.dumps(obj) + "\n")
        self.p.stdin.flush()

    def next_line(self, deadline):
        remain = deadline - time.time()
        if remain <= 0:
            raise TimeoutError("timed out waiting for stdout line")
        try:
            line = self.q.get(timeout=remain)
        except queue.Empty:
            raise TimeoutError("timed out waiting for stdout line")
        if line is None:
            raise EOFError("process exited")
        return line

    def stderr_text(self):
        return redact("".join(self.stderr_lines))

    def close(self):
        try:
            if self.p.poll() is None:
                self.p.kill()
        finally:
            try:
                self.p.wait(timeout=3)
            except Exception:
                pass


def claude_handshake(bin_path, timeout=8):
    started = time.time()
    proc = None
    try:
        args = [bin_path, "-p", "--input-format", "stream-json", "--output-format", "stream-json",
                "--verbose", "--permission-prompt-tool", "stdio"]
        proc = LineProc(args, timeout)
        proc.send({"type": "control_request", "request_id": "lemonade-baseline-1",
                   "request": {"subtype": "initialize"}})
        deadline = time.time() + timeout
        for _ in range(50):
            line = proc.next_line(deadline)
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("type") == "control_response":
                return {
                    "command": " ".join(args),
                    "ok": True,
                    "raw_response": redact(line.strip()),
                    "stderr": proc.stderr_text(),
                    "duration_ms": int((time.time() - started) * 1000),
                }
        return {"command": " ".join(args), "ok": False, "error": "no control_response", "stderr": proc.stderr_text()}
    except EOFError:
        err = proc.stderr_text() if proc else ""
        return {"command": " ".join(args), "ok": False, "error": "process_exited",
                "stderr": err, "duration_ms": int((time.time() - started) * 1000)}
    except Exception as exc:
        return {"command": " ".join(args or []), "ok": False, "error": type(exc).__name__,
                "detail": str(exc), "stderr": proc.stderr_text() if proc else "",
                "duration_ms": int((time.time() - started) * 1000)}
    finally:
        if proc:
            proc.close()


def opencode_acp_probe(bin_path, cwd, timeout=10):
    started = time.time()
    proc = None
    transcript = []
    try:
        args = [bin_path, "acp"]
        proc = LineProc(args, timeout)
        init_req = {
            "jsonrpc": "2.0", "id": 1, "method": "initialize",
            "params": {
                "protocolVersion": 1, "clientCapabilities": {},
                "clientInfo": {"name": "lemonade", "version": "1.0.0"},
            },
        }
        proc.send(init_req)
        transcript.append({"send": redact(json.dumps(init_req))})
        deadline = time.time() + timeout
        init_resp = None
        while time.time() < deadline:
            line = proc.next_line(deadline)
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("id") == 1:
                init_resp = obj
                transcript.append({"recv": redact(line.strip())})
                break
        if init_resp is None:
            return {"command": " ".join(args), "ok": False, "error": "no initialize response", "transcript": transcript}
        proc.send({"jsonrpc": "2.0", "method": "initialized", "params": {}})
        list_req = {"jsonrpc": "2.0", "id": 2, "method": "session/list", "params": {"cwd": cwd, "limit": 10}}
        proc.send(list_req)
        transcript.append({"send": redact(json.dumps(list_req))})
        list_resp = None
        while time.time() < deadline:
            line = proc.next_line(deadline)
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("id") == 2:
                list_resp = obj
                transcript.append({"recv": redact(line.strip())})
                break
        summary = {
            "sessions_returned": None,
            "next_cursor_present": False,
            "session_ids": [],
        }
        if list_resp is not None and "result" in list_resp:
            sessions = list_resp["result"].get("sessions") or []
            summary["sessions_returned"] = len(sessions)
            summary["next_cursor_present"] = bool(list_resp["result"].get("nextCursor"))
            summary["session_ids"] = [str(s.get("sessionId") or s.get("id") or "")[:12] + "..." for s in sessions]
        return {
            "command": " ".join(args),
            "cwd": redact(cwd),
            "ok": init_resp is not None and list_resp is not None,
            "initialize_ok": init_resp is not None,
            "session_list_ok": list_resp is not None and "error" not in (list_resp or {}),
            "summary": summary,
            "transcript": transcript,
            "stderr": proc.stderr_text(),
            "duration_ms": int((time.time() - started) * 1000),
        }
    except EOFError:
        return {"command": " ".join(args or []), "ok": False, "error": "process_exited",
                "transcript": transcript, "stderr": proc.stderr_text() if proc else ""}
    except Exception as exc:
        return {"command": " ".join(args or []), "ok": False, "error": type(exc).__name__,
                "detail": str(exc), "transcript": transcript,
                "stderr": proc.stderr_text() if proc else "",
                "duration_ms": int((time.time() - started) * 1000)}
    finally:
        if proc:
            proc.close()


def codex_probe(bin_path, timeout=10):
    started = time.time()
    proc = None
    transcript = []
    try:
        args = [bin_path, "app-server", "--listen", "stdio://"]
        proc = LineProc(args, timeout)
        deadline = time.time() + timeout
        calls = [
            ("initialize", {"clientInfo": {"name": "lemonade", "version": "1.0.0"},
                            "capabilities": {"experimentalApi": True}}),
            ("account/read", {}),
            ("model/list", {"limit": 20}),
        ]
        results = {}
        for i, (method, params) in enumerate(calls, start=1):
            req = {"jsonrpc": "2.0", "id": i, "method": method, "params": params}
            proc.send(req)
            transcript.append({"send": redact(json.dumps(req))})
            while time.time() < deadline:
                line = proc.next_line(deadline)
                try:
                    obj = json.loads(line)
                except json.JSONDecodeError:
                    continue
                if obj.get("id") == i:
                    results[method] = obj
                    transcript.append({"recv": redact(line.strip())})
                    break
            if method == "initialize" and "result" in results.get(method, {}):
                proc.send({"jsonrpc": "2.0", "method": "initialized", "params": {}})
        model_count = None
        model_ids = []
        model_resp = results.get("model/list", {})
        if "result" in model_resp:
            data = model_resp["result"].get("data") or []
            model_count = len(data)
            model_ids = [str(m.get("id") or m.get("model") or "") for m in data[:20]]
        acct = results.get("account/read", {})
        acct_result = acct.get("result") or {}
        return {
            "command": " ".join(args),
            "ok": all(m in results for m in ["initialize", "account/read", "model/list"]),
            "requires_openai_auth": acct_result.get("requiresOpenaiAuth"),
            "account_present": bool(acct_result.get("account") not in (None, {}, "")),
            "model_count": model_count,
            "model_ids": model_ids,
            "transcript": transcript,
            "stderr": proc.stderr_text(),
            "duration_ms": int((time.time() - started) * 1000),
        }
    except EOFError:
        return {"command": " ".join(args or []), "ok": False, "error": "process_exited",
                "transcript": transcript, "stderr": proc.stderr_text() if proc else ""}
    except Exception as exc:
        return {"command": " ".join(args or []), "ok": False, "error": type(exc).__name__,
                "detail": str(exc), "transcript": transcript,
                "stderr": proc.stderr_text() if proc else "",
                "duration_ms": int((time.time() - started) * 1000)}
    finally:
        if proc:
            proc.close()


def main():
    claude_bin = os.environ.get("LEMONADE_CLAUDE_BIN", "claude")
    opencode_bin = os.environ.get("LEMONADE_OPENCODE_BIN", "opencode")
    codex_bin = os.environ.get("LEMONADE_CODEX_BIN", "codex")
    result = {
        "schema_version": 1,
        "collected_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "note": "Official read-only CLI/protocol probes only; home paths, emails and token-like strings redacted.",
        "versions": {
            "claude": run_cmd([claude_bin, "--version"]),
            "opencode": run_cmd([opencode_bin, "--version"]),
            "codex": run_cmd([codex_bin, "--version"]),
        },
        "claude": {
            "auth_status": run_cmd([claude_bin, "auth", "status"]),
            "agents": run_cmd([claude_bin, "agents", "--json", "--all"]),
            "control_handshake": claude_handshake(claude_bin),
        },
        "opencode": {
            "models": run_cmd([opencode_bin, "models"]),
            "acp": opencode_acp_probe(opencode_bin, HOME),
        },
        "codex": {
            "login_status": run_cmd([codex_bin, "login", "status"]),
            "app_server": codex_probe(codex_bin),
        },
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n")
    print(f"wrote {OUT.relative_to(ROOT)}")
    print(json.dumps({
        "claude_handshake_ok": result["claude"]["control_handshake"].get("ok"),
        "opencode_acp_ok": result["opencode"]["acp"].get("ok"),
        "opencode_sessions": result["opencode"]["acp"].get("summary", {}).get("sessions_returned"),
        "codex_app_server_ok": result["codex"]["app_server"].get("ok"),
        "codex_models": result["codex"]["app_server"].get("model_count"),
    }, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    sys.exit(main())
