"""Count Flow activity from local Claude Code and Codex transcripts."""
import argparse
from collections import Counter
from datetime import date, datetime
import json
from pathlib import Path
import re
import shlex


FLOW_TERMS = re.compile(r"\bflow (?:task|project|brief|skill|inbox|update)s?\b", re.I)
FLOW_CONTEXT = ("You are running inside a flow execution session for task",
                "flow session → task")
CODEX_CONTEXT = ("<environment_context>", "# AGENTS.md instructions for ")
QUESTION_TOOLS = {"AskUserQuestion", "request_user_input"}
SHELL_TOOLS = {"Bash", "exec_command", "shell_command"}
VERSION = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9]+(?:[.-][a-zA-Z0-9]+)*)?")
VERSION_HINT = re.compile(
    r"flow-version-stale: " + VERSION.pattern + r" — the running flow binary is ("
    + VERSION.pattern + r") but a newer release is available\."
)
TOTALS = ("chats", "user_messages", "agent_questions", "flow_term_replies",
          "helper_runs", "tokens")
IDLE_SECONDS = 300


def mapping(value):
    return value if isinstance(value, dict) else {}


def records(path):
    try:
        with path.open(encoding="utf-8", errors="replace") as log:
            for line in log:
                try:
                    rec = mapping(json.loads(line))
                    timestamp = datetime.fromisoformat(rec["timestamp"].replace("Z", "+00:00"))
                    if timestamp.tzinfo is not None:
                        yield timestamp, rec
                except (KeyError, ValueError, AttributeError):
                    continue
    except OSError:
        return


def blocks(content):
    return [block for block in content if isinstance(block, dict)] if isinstance(content, list) else []


def text_content(content):
    if isinstance(content, str):
        return content
    return "\n".join(block["text"] for block in blocks(content)
                     if isinstance(block.get("text"), str)).strip()


def token_number(value):
    return value if type(value) is int and value >= 0 else 0


def flow_commands(command):
    """Recognize direct CLI calls at shell command boundaries."""
    lexer = shlex.shlex(command, posix=True, punctuation_chars="();<>|&\n")
    lexer.whitespace = " \t\r"
    lexer.whitespace_split = True
    try:
        words = list(lexer)
    except ValueError:
        return
    args = []
    for word in [*words, ";"]:
        if all(char in ";&|()\n" for char in word):
            while args and re.match(r"^[a-zA-Z_]\w*=", args[0]):
                args.pop(0)
            if args and args[0].rsplit("/", 1)[-1] == "flow":
                yield args[1:]
            args = []
        else:
            args.append(word)


class Chat:
    def __init__(self):
        self.used_flow = False
        self.counts = Counter()
        self.times = set()
        self.versions = set()
        self.version_calls = set()
        self.claude_tokens = {}
        self.codex_total = 0

    def message(self, role, content, time, in_window, injected=False):
        text = text_content(content)
        bound = any(marker in text for marker in FLOW_CONTEXT)
        self.used_flow |= bound
        if in_window and (bound or injected or role == "developer"):
            self.versions.update(VERSION_HINT.findall(text))
        if not in_window or injected or bound or not text.strip():
            return
        if role == "user":
            self.counts["user_messages"] += 1
        elif role == "assistant":
            self.counts["agent_questions"] += text.rstrip().endswith("?")
            self.counts["flow_term_replies"] += bool(FLOW_TERMS.search(text))
        else:
            return
        self.times.add(time)

    def tool(self, name, arguments, call_id, time, in_window):
        if not isinstance(name, str):
            return
        args = mapping(arguments)
        if name == "Skill" and args.get("skill") in ("flow", "flow:flow"):
            self.used_flow = True
        command = args.get("command", args.get("cmd"))
        if name in SHELL_TOOLS and isinstance(command, str):
            for argv in flow_commands(command):
                self.used_flow = True
                if argv == ["--version"] and isinstance(call_id, str):
                    self.version_calls.add(call_id)
                if in_window and (argv[:1] == ["auto"] or
                                  (argv[:1] == ["do"] and "--auto" in argv[1:])):
                    self.counts["helper_runs"] += 1
        if in_window:
            self.times.add(time)
            self.counts["agent_questions"] += name in QUESTION_TOOLS

    def result(self, call_id, output, time, in_window):
        if not in_window:
            return
        self.times.add(time)
        if isinstance(call_id, str) and call_id in self.version_calls:
            # Codex may prepend tool status. Only emit a complete version line.
            for line in text_content(output).splitlines():
                if VERSION.fullmatch(line):
                    self.versions.add(line)

    def claude(self, rec, time, in_window):
        role = rec["type"]
        if role not in ("user", "assistant"):
            return
        msg = mapping(rec.get("message"))
        content = msg.get("content")
        self.message(role, content, time, in_window, rec.get("isMeta"))
        if role == "assistant":
            usage = mapping(msg.get("usage"))
            total = sum(token_number(usage.get(key)) for key in (
                "input_tokens", "output_tokens", "cache_creation_input_tokens",
                "cache_read_input_tokens",
            ))
            # Claude can log several blocks carrying the same API usage.
            key = msg.get("id")
            previous = self.claude_tokens.get(key, 0) if isinstance(key, str) else 0
            if total > previous:
                if isinstance(key, str):
                    self.claude_tokens[key] = total
                if in_window:
                    self.counts["tokens"] += total - previous
        for block in blocks(content):
            if role == "assistant" and block.get("type") == "tool_use":
                self.tool(block.get("name"), block.get("input"), block.get("id"), time, in_window)
            if role == "user" and block.get("type") == "tool_result":
                self.result(block.get("tool_use_id"), block.get("content"), time, in_window)

    def codex(self, rec, time, in_window):
        item = mapping(rec.get("payload"))
        kind = item.get("type")
        if rec["type"] == "response_item":
            if kind == "message":
                role = item.get("role")
                content = text_content(item.get("content"))
                injected = role == "user" and content.lstrip().startswith(CODEX_CONTEXT)
                self.message(role, content, time, in_window, injected)
            elif kind in ("function_call", "custom_tool_call"):
                args = item.get("arguments", item.get("input"))
                if isinstance(args, str):
                    try:
                        args = json.loads(args)
                    except ValueError:
                        args = None
                self.tool(item.get("name"), args, item.get("call_id"), time, in_window)
            elif kind in ("function_call_output", "custom_tool_call_output"):
                self.result(item.get("call_id"), item.get("output"), time, in_window)
        elif rec["type"] == "event_msg" and kind == "token_count":
            usage = mapping(mapping(item.get("info")).get("total_token_usage"))
            total = token_number(usage.get("total_tokens"))
            if total:
                # Cumulative usage can repeat, or reset when a session resumes.
                previous = self.codex_total if total >= self.codex_total else 0
                if in_window:
                    self.counts["tokens"] += total - previous
                self.codex_total = total

    def active_seconds(self):
        times = sorted(self.times)
        gaps = ((end - start).total_seconds() for start, end in zip(times, times[1:]))
        return sum(gap for gap in gaps if gap <= IDLE_SECONDS)


def score(home, since, until):
    totals = Counter({metric: 0 for metric in TOTALS})
    seconds = 0
    versions = set()
    locations = (
        (home / ".claude" / "projects", "*/*.jsonl", Chat.claude),
        (home / ".codex" / "sessions", "**/rollout-*.jsonl", Chat.codex),
        (home / ".codex" / "archived_sessions", "rollout-*.jsonl", Chat.codex),
    )
    for directory, pattern, read_record in locations:
        for path in directory.glob(pattern):
            chat = Chat()
            for timestamp, rec in records(path):
                in_window = since <= timestamp.astimezone().date() <= until
                if isinstance(rec.get("type"), str):
                    read_record(chat, rec, timestamp, in_window)
            if chat.used_flow and chat.times:
                totals["chats"] += 1
                totals.update(chat.counts)
                seconds += chat.active_seconds()
                versions.update(chat.versions)
    return {**totals, "active_minutes": round(seconds / 60, 2),
            "flow_versions": sorted(versions)}


def main():
    parser = argparse.ArgumentParser(
        description=__doc__,
        epilog="Both dates are inclusive in the local timezone. Output is aggregate JSON.",
    )
    parser.add_argument("--since", type=date.fromisoformat, required=True, metavar="YYYY-MM-DD")
    parser.add_argument("--until", type=date.fromisoformat, required=True, metavar="YYYY-MM-DD")
    args = parser.parse_args()
    if args.since > args.until:
        parser.error("--since must be on or before --until")
    print(json.dumps(score(Path.home(), args.since, args.until), indent=2))


if __name__ == "__main__":
    main()
