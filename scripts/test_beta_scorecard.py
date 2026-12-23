import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("beta-scorecard.py").resolve()
PRIVATE = "synthetic-private-orchard"


def row(kind, time, **fields):
    return {"type": kind, "timestamp": time, **fields}


def codex(kind, time, **fields):
    return row("response_item", time, payload={"type": kind, **fields})


def message(role, time, text):
    return codex("message", time, role=role, content=[{"text": text}])


class BetaScorecardTest(unittest.TestCase):
    def run_scorecard(self, files):
        with tempfile.TemporaryDirectory() as home:
            for relative, records in files.items():
                path = Path(home, relative)
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text("bad json\n" + "\n".join(map(json.dumps, records)) + "\n")
            result = subprocess.run(
                [sys.executable, "-I", str(SCRIPT), "--since", "2026-01-02",
                 "--until", "2026-01-02"],
                env={**os.environ, "HOME": home, "TZ": "UTC",
                     "FLOW_ROOT": str(Path(home, "flow-root"))},
                check=True, capture_output=True, text=True,
            )
        self.assertEqual(result.stderr, "")
        return result.stdout

    def test_counts_from_both_harnesses(self):
        day = "2026-01-02T"
        start, middle, end = (day + clock for clock in ("00:00:00Z", "00:01:00Z", "00:02:00Z"))
        old = "2026-01-01T23:59:59Z"
        next_day = "2026-01-03T00:00:00Z"

        def tokens(time, total):
            return row("event_msg", time, payload={
                "type": "token_count", "info": {"total_token_usage": {"total_tokens": total}},
            })

        stdout = self.run_scorecard({
            ".claude/projects/example/chat.jsonl": [
                row("user", start, message={"content": PRIVATE}),
                row("user", start, entrypoint="cli", promptSource="typed", message={"content": PRIVATE}),
                row("user", start, promptSource="queued", message={"content": PRIVATE}),
                row("user", start, origin={"kind": "human"}, message={"content": PRIVATE}),
                row("user", start, isCompactSummary=True, message={"content": PRIVATE}),
                row("user", start, promptSource="system", message={"content": PRIVATE}),
                row("user", start, promptSource="queued", origin={"kind": "peer"},
                    message={"content": PRIVATE}),
                *[row("user", start, message={"content": wrapper}) for wrapper in (
                    "<task-notification>Done</task-notification>", "<command-name>example",
                    "<system-reminder>Example", "[Request interrupted by user]",
                    "Another Claude session sent a message", "Stop hook feedback: Example",
                )],
                row("user", start, isMeta=True, message={"content":
                    "flow-version-stale: v0.2.0 — the running flow binary is "
                    "v0.2.0-beta.1 but a newer release is available."}),
                row("assistant", middle, message={
                    "id": "example-turn",
                    "usage": {"input_tokens": 11, "output_tokens": 13,
                              "cache_read_input_tokens": 17, "cache_creation_input_tokens": 19},
                    "content": [{"type": "tool_use", "name": "Bash",
                                 "input": {"command": "flow auto example"}}],
                }),
                row("assistant", end, message={
                    "id": "example-turn",
                    "usage": {"input_tokens": 11, "output_tokens": 13,
                              "cache_read_input_tokens": 17, "cache_creation_input_tokens": 19},
                    "content": [{"type": "text", "text": "Open the flow task?"},
                                {"type": "tool_use", "name": "AskUserQuestion", "input": {}}],
                }),
                row("user", next_day, message={"content": "Outside the window"}),
            ],
            ".claude/projects/example/sdk.jsonl": [
                row("user", old, entrypoint="sdk-cli", message={"content": "Synthetic job"}),
                row("assistant", end, message={
                    "usage": {"output_tokens": 500},
                    "content": [{"type": "tool_use", "name": "Bash",
                                 "input": {"command": "flow auto example"}}],
                }),
            ],
            ".codex/sessions/2026/01/01/rollout-example.jsonl": [
                tokens(old, 100),
                message("user", start, PRIVATE),
                message("user", start, " [flow-bus wake] Example"),
                message("user", start, "flow-bus: Example"),
                message("user", start, "<system-reminder>Example</system-reminder>"),
                row("event_msg", start, payload={"type": "user_message", "message": PRIVATE}),
                codex("function_call", middle, name="exec_command", call_id="example-1",
                      arguments=json.dumps({"cmd": "cd example\nflow do --fresh example --auto"})),
                codex("function_call", middle, name="exec_command", call_id="example-2",
                      arguments=json.dumps({"cmd": "flow --version"})),
                codex("function_call_output", middle, call_id="example-2",
                      output="Chunk ID: example\nFinal output:\nv0.2.0-beta.1\n"),
                message("assistant", end, "I opened the flow task."),
                tokens(end, 135),
                tokens(end, 135),
            ],
            ".codex/sessions/extra/rollout-other.jsonl": [
                message("user", start, "plain chat"),
                message("assistant", end, "The river will flow?"),
                tokens(end, 500),
            ],
            **{
                f".codex/sessions/extra/rollout-headless-{index}.jsonl": [
                    {"type": "session_meta", "payload": meta},
                    message("user", start, "Synthetic job"),
                    message("developer", start, 'flow session → task "example" (example).'),
                    message("assistant", end, "Open the flow task?"),
                    tokens(end, 500),
                ]
                for index, meta in enumerate(({"source": "exec"}, {"originator": "codex_exec"}))
            },
        })
        self.assertEqual(json.loads(stdout), {
            "chats": 2, "user_messages": 5, "agent_questions": 2,
            "flow_term_replies": 2, "helper_runs": 2, "tokens": 95,
            "active_minutes": 4.0, "flow_versions": ["v0.2.0-beta.1"],
        })

    def test_keeps_flow_calls_before_lexer_failure(self):
        time = "2026-01-02T00:00:00Z"
        stdout = self.run_scorecard({
            ".codex/sessions/rollout-example.jsonl": [
                codex("function_call", time, name="exec_command", call_id="example",
                      arguments=json.dumps({"cmd": "flow auto example; flow --version\n"
                                            "cat <<EOF\nit's text\nEOF"})),
                codex("function_call_output", time, call_id="example", output="v0.2.0"),
            ],
        })
        report = json.loads(stdout)
        self.assertEqual(report["helper_runs"], 1)
        self.assertEqual(report["flow_versions"], ["v0.2.0"])

    def test_type_checker_calls_do_not_identify_flow_chats(self):
        time = "2026-01-02T00:00:00Z"
        files = {
            f".codex/sessions/rollout-{index}.jsonl": [
                codex("function_call", time, name="exec_command", call_id="example",
                      arguments=json.dumps({"cmd": command})),
                codex("function_call_output", time, call_id="example", output="v9.9.9"),
            ]
            for index, command in enumerate((
                "flow check", "flow status", "flow init", "flow version", "flow ast",
                "flow", "flow --version", "flow unknown", "flow stop",
            ))
        }
        files[".codex/sessions/rollout-bound.jsonl"] = [
            codex("function_call", time, name="exec_command", call_id="version",
                  arguments=json.dumps({"cmd": "flow --version"})),
            codex("function_call_output", time, call_id="version", output="v0.2.0"),
            message("developer", time, 'flow session → task "example" (example).'),
        ]
        report = json.loads(self.run_scorecard(files))
        self.assertEqual(report["chats"], 1)
        self.assertEqual(report["flow_versions"], ["v0.2.0"])

    def test_output_does_not_contain_transcript_text(self):
        time = "2026-01-02T00:00:00Z"
        stdout = self.run_scorecard({
            f".codex/sessions/{PRIVATE}/rollout-{PRIVATE}.jsonl": [
                message("developer", time, f'flow session → task "{PRIVATE}" ({PRIVATE}).'),
                message("user", time, PRIVATE),
                message("user", time, f"<environment_context>{PRIVATE}</environment_context>"),
                codex("function_call", time, name="exec_command", call_id=PRIVATE,
                      arguments=json.dumps({"cmd": "flow --version"})),
                codex("function_call_output", time, call_id=PRIVATE,
                      output=f"Final output:\nv0.2.0-{PRIVATE}\nv0.2.0-beta\n"
                         "v0.2.0-alpha.1\nv0.2.0-beta.2\nv0.2.0-rc1\n"),
                message("assistant", time, f"Open the flow task {PRIVATE}?"),
            ],
        })
        self.assertNotIn(PRIVATE, stdout)
        self.assertEqual(json.loads(stdout), {
            "chats": 1, "user_messages": 1, "agent_questions": 1,
            "flow_term_replies": 1, "helper_runs": 0, "tokens": 0,
            "active_minutes": 0.0,
            "flow_versions": ["v0.2.0-alpha.1", "v0.2.0-beta.2", "v0.2.0-rc1"],
        })


if __name__ == "__main__":
    unittest.main()
