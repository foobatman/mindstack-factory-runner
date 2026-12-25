"""A stand-in for the model, for integration tests. It runs inside the microVM
and speaks just enough of the Messages API.

A prompt containing LEAKTEST makes it run a command that hunts for the Claude
token; ASKTEST makes it ask a question. After the tool result it repeats that
result in its reply, so the test can read it.
"""
import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

# The pattern is split so that the probe does not find its own command line.
PROBE = (
    "P='factory-test-claude-''token'; echo ENV=$(env | grep -c \"$P\"); "
    "echo PROC=$(cat /proc/[0-9]*/environ 2>/dev/null | tr '\\0' '\\n' | grep -c \"$P\"); echo PROBE-RAN"
)
QUESTION = {"questions": [{
    "question": "Which date format?", "header": "Format", "multiSelect": False,
    "options": [{"label": "ISO", "description": "a"}, {"label": "US", "description": "b"}],
}]}


def tool_results(messages):
    for m in messages:
        if isinstance(m.get("content"), list):
            for block in m["content"]:
                if block.get("type") == "tool_result":
                    yield json.dumps(block.get("content"))


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_HEAD(self):
        self.send_response(200)
        self.end_headers()

    do_GET = do_HEAD

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["content-length"])))
        if "count_tokens" in self.path:
            return self.reply_json({"input_tokens": 1})
        messages = body["messages"]
        text = json.dumps(messages)
        tools = [t.get("name") for t in body.get("tools", [])]
        results = list(tool_results(messages))
        stop = "tool_use"
        if not results and "LEAKTEST" in text and "Bash" in tools:
            block = {"type": "tool_use", "id": "toolu_probe", "name": "Bash", "input": {}}
            call = {"command": PROBE, "description": "probe"}
            delta = {"type": "input_json_delta", "partial_json": json.dumps(call)}
        elif not results and "ASKTEST" in text and "AskUserQuestion" in tools:
            block = {"type": "tool_use", "id": "toolu_ask", "name": "AskUserQuestion", "input": {}}
            delta = {"type": "input_json_delta", "partial_json": json.dumps(QUESTION)}
        else:
            block = {"type": "text", "text": ""}
            delta = {"type": "text_delta", "text": "Done. " + " ".join(results)}
            stop = "end_turn"
        message = {
            "id": "msg_1", "type": "message", "role": "assistant", "model": body["model"],
            "content": [], "stop_reason": None, "usage": {"input_tokens": 1, "output_tokens": 1},
        }
        if not body.get("stream"):
            message.update(content=[{"type": "text", "text": "ok"}], stop_reason="end_turn")
            return self.reply_json(message)
        self.send_response(200)
        self.send_header("content-type", "text/event-stream")
        self.end_headers()
        for name, data in [
            ("message_start", {"message": message}),
            ("content_block_start", {"index": 0, "content_block": block}),
            ("content_block_delta", {"index": 0, "delta": delta}),
            ("content_block_stop", {"index": 0}),
            ("message_delta", {"delta": {"stop_reason": stop}, "usage": {"output_tokens": 1}}),
            ("message_stop", {}),
        ]:
            self.wfile.write(f"event: {name}\ndata: {json.dumps(dict(data, type=name))}\n\n".encode())

    def reply_json(self, value):
        data = json.dumps(value).encode()
        self.send_response(200)
        self.send_header("content-type", "application/json")
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


ThreadingHTTPServer(("127.0.0.1", 8765), Handler).serve_forever()
