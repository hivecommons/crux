#!/usr/bin/env python3
"""Stub OpenAI-compatible chat-completions provider for the repeat-failure
harnesses. The first request in a conversation answers with one shell tool
call running RF_COMMAND (default `ls /nonexistent`); any request that already
carries a tool result answers with plain text, so the CLI ends its turn.

Usage: stub_provider.py <port-file>   (binds 127.0.0.1 on a free port and
writes the port to <port-file>). Tool name: RF_TOOL (default `bash`).
RF_EXTRA_ARGS, a JSON object, adds arguments to the tool call next to
`command` (a CLI whose shell tool requires more fields); RF_ARGS, a JSON
object, replaces the arguments outright (a shell tool whose schema has no
`command`, such as Cline's `run_commands`). RF_FINISH_TOOL, with its
arguments in RF_FINISH_ARGS, is called after the first tool result instead
of answering with text (a CLI whose turn ends only through a completion tool,
such as Cline's `submit_and_exit`); chat completions only.

A POST to a path ending in /responses is answered in the OpenAI Responses
streaming format instead (Muse Code), one ending in /messages in the
Anthropic Messages format (Claude Code, which also gets a token count from
/messages/count_tokens), and one containing :streamGenerateContent or
:generateContent in the native Gemini generateContent format (Gemini CLI,
which also gets a token count from :countTokens); in all of them, a request
that does not offer the tool (a background helper agent) answers with plain
text.
"""
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

COMMAND = os.environ.get("RF_COMMAND", "ls /nonexistent")
TOOL = os.environ.get("RF_TOOL", "bash")
EXTRA_ARGS = json.loads(os.environ.get("RF_EXTRA_ARGS") or "{}")
ARGS = json.loads(os.environ.get("RF_ARGS") or "null")
FINISH_TOOL = os.environ.get("RF_FINISH_TOOL", "")
FINISH_ARGS = json.loads(os.environ.get("RF_FINISH_ARGS") or "{}")


def tool_args():
    return ARGS if ARGS is not None else dict(EXTRA_ARGS, command=COMMAND)
MODEL = "rf-stub"


def chunk(delta, finish=None):
    return {
        "id": "rf-stub",
        "object": "chat.completion.chunk",
        "created": 0,
        "model": MODEL,
        "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
    }


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        body = json.dumps({"object": "list", "data": [{"id": MODEL, "object": "model"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))) or b"{}")
        path = self.path.split("?", 1)[0].rstrip("/")
        if path.endswith("/responses"):
            self.responses_api(req)
            return
        if path.endswith("/messages/count_tokens"):
            self.send_json({"input_tokens": 1})
            return
        if path.endswith("/messages"):
            self.messages_api(req)
            return
        if path.endswith(":countTokens"):
            self.send_json({"totalTokens": 1})
            return
        if ":streamGenerateContent" in path or ":generateContent" in path:
            self.generate_content_api(req, stream=":streamGenerateContent" in path)
            return
        results = sum(1 for m in req.get("messages", []) if m.get("role") == "tool")
        if FINISH_TOOL and results == 1:
            call = {"index": 0, "id": "call_rf_2", "type": "function",
                    "function": {"name": FINISH_TOOL, "arguments": json.dumps(FINISH_ARGS)}}
            results = 0
        else:
            call = {"index": 0, "id": "call_rf_1", "type": "function",
                    "function": {"name": TOOL, "arguments": json.dumps(tool_args())}}
        answered = results > 0
        if answered:
            events = [chunk({"role": "assistant", "content": "DONE"}), chunk({}, "stop")]
        else:
            events = [chunk({"role": "assistant", "tool_calls": [call]}), chunk({}, "tool_calls")]
        if not req.get("stream"):
            msg = {"role": "assistant", "content": "DONE"} if answered else {
                "role": "assistant", "content": None, "tool_calls": [dict(call, index=None)]}
            body = json.dumps({"id": "rf-stub", "object": "chat.completion", "model": MODEL,
                               "choices": [{"index": 0, "message": msg,
                                            "finish_reason": "stop" if answered else "tool_calls"}],
                               "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for ev in events:
            self.wfile.write(b"data: " + json.dumps(ev).encode() + b"\n\n")
        usage = chunk({})
        usage["choices"] = []
        usage["usage"] = {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
        self.wfile.write(b"data: " + json.dumps(usage).encode() + b"\n\n")
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()

    def responses_api(self, req):
        offered = ('"name": "%s"' % TOOL) in json.dumps(req.get("tools", []))
        answered = not offered or any(
            isinstance(i, dict) and i.get("type") == "function_call_output" for i in req.get("input", []))
        if answered:
            item = {"type": "message", "id": "msg_rf_1", "role": "assistant", "status": "completed",
                    "content": [{"type": "output_text", "text": "DONE", "annotations": []}]}
        else:
            item = {"type": "function_call", "id": "fc_rf_1", "call_id": "call_rf_1", "name": TOOL,
                    "arguments": json.dumps(tool_args()), "status": "completed"}
        resp = {"id": "resp_rf", "object": "response", "created_at": 0, "model": MODEL, "status": "completed",
                "output": [item], "usage": {"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}
        events = [
            {"type": "response.created", "response": dict(resp, status="in_progress", output=[])},
            {"type": "response.output_item.added", "output_index": 0, "item": item},
            {"type": "response.output_item.done", "output_index": 0, "item": item},
            {"type": "response.completed", "response": resp},
        ]
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for seq, ev in enumerate(events):
            ev["sequence_number"] = seq
            self.wfile.write(b"event: " + ev["type"].encode() + b"\ndata: " + json.dumps(ev).encode() + b"\n\n")
        self.wfile.flush()

    def send_json(self, obj):
        body = json.dumps(obj).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def generate_content_api(self, req, stream):
        # Gemini CLI (GEMINI_API_KEY auth with GOOGLE_GEMINI_BASE_URL pointed
        # at the stub): the native generateContent format, streamed as SSE
        # (`…:streamGenerateContent?alt=sse`). A request whose tools do not
        # offer the shell tool (a helper agent) or that already carries a
        # functionResponse answers with plain text, so the CLI ends its turn.
        offered = any(fd.get("name") == TOOL
                      for t in req.get("tools", []) for fd in t.get("functionDeclarations", []))
        answered = not offered or any(
            p.get("functionResponse") for m in req.get("contents", [])
            for p in m.get("parts", []))
        if answered:
            part = {"text": "DONE"}
        else:
            part = {"functionCall": {"name": TOOL, "args": tool_args()}}
        resp = {"candidates": [{"content": {"parts": [part], "role": "model"},
                                "finishReason": "STOP", "index": 0}],
                "usageMetadata": {"promptTokenCount": 1, "candidatesTokenCount": 1,
                                  "totalTokenCount": 2},
                "modelVersion": MODEL}
        if not stream:
            self.send_json(resp)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        self.wfile.write(b"data: " + json.dumps(resp).encode() + b"\n\n")
        self.wfile.flush()

    def messages_api(self, req):
        offered = any(t.get("name") == TOOL for t in req.get("tools", []))
        answered = not offered or any(
            isinstance(b, dict) and b.get("type") == "tool_result"
            for m in req.get("messages", []) if isinstance(m.get("content"), list)
            for b in m["content"])
        if answered:
            block = {"type": "text", "text": "DONE"}
        else:
            block = {"type": "tool_use", "id": "toolu_rf_1", "name": TOOL,
                     "input": tool_args()}
        stop = "end_turn" if answered else "tool_use"
        msg = {"id": "msg_rf_1", "type": "message", "role": "assistant", "model": MODEL,
               "content": [block], "stop_reason": stop, "stop_sequence": None,
               "usage": {"input_tokens": 1, "output_tokens": 1}}
        if not req.get("stream"):
            self.send_json(msg)
            return
        if answered:
            start, delta = dict(block, text=""), {"type": "text_delta", "text": block["text"]}
        else:
            start = dict(block, input={})
            delta = {"type": "input_json_delta", "partial_json": json.dumps(block["input"])}
        events = [
            {"type": "message_start", "message": dict(msg, content=[], stop_reason=None)},
            {"type": "content_block_start", "index": 0, "content_block": start},
            {"type": "content_block_delta", "index": 0, "delta": delta},
            {"type": "content_block_stop", "index": 0},
            {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None},
             "usage": {"output_tokens": 1}},
            {"type": "message_stop"},
        ]
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for ev in events:
            self.wfile.write(b"event: " + ev["type"].encode() + b"\ndata: " + json.dumps(ev).encode() + b"\n\n")
        self.wfile.flush()


def main():
    # Threaded: a client that holds one connection open idle (Cline does)
    # must not stall its next request.
    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    with open(sys.argv[1], "w") as f:
        f.write(str(server.server_address[1]))
    server.serve_forever()


if __name__ == "__main__":
    main()
