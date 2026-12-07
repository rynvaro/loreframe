#!/usr/bin/env python3
"""Fake OpenAI-compatible endpoint for the editor creator e2e test.

Same contract as the T10 live-smoke fake provider
(~/workspace/tools/tmp/loreframe-smoke-provider.py), plus a
"creator propose page" trigger: it returns a propose_changes tool
call that first declares a work-local asset key (shop_art, backed by
the catalog asset bookshop_v1, 1500x1000, ratio 1.5) and then adds a
scene page (shop, "The Shop") using it, so the candidate validates
against the real work. The page trigger is checked before the plain
"creator propose" trigger ("creator propose page" contains it).

Serves POST /chat/completions (any POST path, actually) as an SSE
stream:
  - a tool result carrying a candidateId -> text answer "Proposed."
  - "creator propose page" in the request -> propose_changes with
    upsert_asset + upsert_page (adds "The Shop")
  - "creator propose" in the request -> one propose_changes tool call
  - anything else -> text answer "Hello there."
  - "block please" -> holds the response open until the client
    disconnects.
"""
import json
import re
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def chunk(delta, finish):
    return (
        'data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,'
        '"model":"test-model","choices":[{"index":0,"delta":' + delta +
        ',"finish_reason":' + finish + '}],"usage":null}\n\n'
    )


def text_answer(text):
    return chunk(json.dumps({"content": text}), '"stop"') + "data: [DONE]\n\n"


def tool_call_answer(call_id, name, args):
    delta = json.dumps({"tool_calls": [{"index": 0, "id": call_id,
                                        "type": "function",
                                        "function": {"name": name, "arguments": json.dumps(args)}}]})
    return chunk(delta, '"tool_calls"') + "data: [DONE]\n\n"


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length) if length else b""
        body = raw.decode("utf-8", "replace")
        request = json.loads(body)
        messages = request.get("messages", [{}])
        last_message = messages[-1]
        user_text = next((str(item.get("content", "")) for item in reversed(messages) if item.get("role") == "user"), "")
        if last_message.get("role") == "user" and str(last_message.get("content", "")).split("\n\n", 1)[0] == "Please fail this reply.":
            self.send_response(500)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(b'{"error":{"message":"Synthetic model failure"}}')
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        if "block please" in body:
            # Hold the response open until the client disconnects.
            try:
                while True:
                    b = self.rfile.read(1)
                    if not b:
                        break
            except Exception:
                pass
            return
        tools = [item.get("function", {}).get("name") for item in request.get("tools", [])]
        if tools == ["stage_story_draft"]:
            if last_message.get("role") == "tool":
                payload = text_answer("Draft staged.")
            else:
                spec = json.loads(user_text)
                fields = {"title": "The Low Tide", "characterName": "Mira",
                          "characterPersona": "A guide", "opening": "Welcome to the coast."}
                if "Optionally stage" in str(messages[0].get("content", "")):
                    fields["initialWorldbook"] = [{"keywords": ["lighthouse，灯塔", "LIGHTHOUSE"],
                                                   "content": "Low tide reveals a hidden door."}]
                if spec["brief"] == "Fixture: no draft.":
                    payload = text_answer("No tool called.")
                else:
                    payload = tool_call_answer("init_story", "stage_story_draft", fields)
        elif tools == ["generate_asset"]:
            if last_message.get("role") == "tool":
                payload = text_answer("Drawing submitted.")
            else:
                spec = json.loads(last_message["content"])
                if spec["brief"] == "Fixture: do not draw.":
                    self.wfile.write(text_answer("No drawing submitted.").encode("utf-8"))
                    return
                width, height = spec["width"], spec["height"]
                anchors = spec.get("anchorNames", [])
                background = next(name for name in ("background", "wall", "plaster") if name not in anchors)
                groups = [{"name": background, "shapes": [
                    {"kind": "rect", "color": "#f9dfba", "values": [0, 0, width, height]},
                    {"kind": "rect", "color": "#a9674c", "values": [0, height * 0.75, width, height * 0.25]},
                ]}]
                for i, name in enumerate(anchors):
                    groups.append({"name": name, "shapes": [
                        {"kind": "rect", "color": "#625448", "values": [
                            width * (i + 1) / 20, height * 0.25, width * 0.07, height * 0.5
                        ]}
                    ]})
                payload = tool_call_answer("draw_fixture", "generate_asset", {"groups": groups})
        elif user_text.startswith(("fixture suggest coast", "Create a seaside scene with a Go to beach button.")) and not re.search(r"^Selection: catalog_asset ", user_text, re.MULTILINE):
            if last_message.get("role") == "tool":
                payload = text_answer("Choose the amber coast or the blue coast.\n\n" + ("The options have different styles and were found in the catalog.\n\n" * 30))
            else:
                payload = tool_call_answer("coast_search", "search_assets", {"category": "fixture coast", "role": "background"})
        elif user_text.startswith(("fixture suggest coast", "fixture use selected coast", "Create a seaside scene with a Go to beach button.")):
            selected = re.search(r"^Selection: catalog_asset ([A-Za-z0-9_-]+)$", user_text, re.MULTILINE)
            id = selected.group(1) if selected else ""
            if not id:
                payload = text_answer("No host-selected asset.")
            elif last_message.get("role") != "tool":
                payload = tool_call_answer("coast_read", "read_resource", {"kind": "catalog_asset", "id": id})
            elif "candidateId" in str(last_message.get("content", "")):
                payload = text_answer("The beach proposal is ready.")
            else:
                item = json.loads(last_message["content"])["asset"]
                payload = tool_call_answer("coast_propose", "propose_changes", {"operations": [
                    {"op": "upsert_asset", "id": "coast_art", "asset": {"kind": "image", "catalogId": id}},
                    {"op": "upsert_page", "id": "beach", "page": {"title": "Beach", "layout": {
                        "kind": "scene", "backgroundAssetId": "coast_art", "aspectRatio": item["aspectRatio"]}}},
                    {"op": "upsert_action", "id": "go_beach", "action": {"effects": [{"kind": "navigate", "pageId": "beach"}]}},
                    {"op": "upsert_element", "pageId": "chat", "element": {
                        "id": "go_beach", "kind": "button", "label": "Go to beach", "actionId": "go_beach"}},
                ]})
        elif user_text.startswith(("Where is the lighthouse?", "What is the weather?", "请问灯塔在哪里？", "请问旧码头怎么走？", "请问渡口怎么走？")):
            payload = text_answer("The worldbook reached the model." if "Low tide reveals a hidden door." in body
                                  else "This turn has no worldbook entry.")
        elif user_text.startswith("fixture add pier lore") and "propose_changes" in tools:
            if last_message.get("role") == "tool":
                payload = text_answer("The pier lore proposal is ready.")
            else:
                payload = tool_call_answer("propose_pier_lore", "propose_changes", {"operations": [
                    {"op": "upsert_worldbook_entry", "id": "pier_lore", "entry": {
                        "enabled": True, "keywords": ["旧码头", "老码头"],
                        "content": "A silver key lies under the old pier.",
                    }},
                ]})
        elif user_text.startswith(("码头有船吗？", "请问老码头在哪里？")):
            payload = text_answer("The pier lore reached the model." if "A silver key lies under the old pier." in body
                                  else "This turn has no pier lore.")
        elif user_text.startswith("fixture proposal ") and "propose_changes" in tools:
            if last_message.get("role") == "tool":
                payload = text_answer("The scene proposal is ready.")
            else:
                turn = "second" if user_text.startswith("fixture proposal second") else "first"
                payload = tool_call_answer("propose_" + turn, "propose_changes", {"operations": [
                    {"op": "upsert_asset", "id": "room_art", "asset": {"kind": "image", "catalogId": "bookshop_v1"}},
                    {"op": "upsert_page", "id": turn + "_room", "page": {
                        "title": turn.capitalize() + " Reading Room",
                        "layout": {"kind": "scene", "backgroundAssetId": "room_art", "aspectRatio": 1.5},
                    }},
                ]})
        elif "candidateId" in body:
            payload = text_answer("Proposed.")
        elif "creator propose page" in body:
            payload = tool_call_answer(
                "call_1", "propose_changes",
                {"operations": [
                    {"op": "upsert_asset", "id": "shop_art",
                     "asset": {"kind": "image", "catalogId": "bookshop_v1"}},
                    {"op": "upsert_page", "id": "shop",
                     "page": {"title": "The Shop",
                              "layout": {"kind": "scene",
                                         "backgroundAssetId": "shop_art",
                                         "aspectRatio": 1.5}}},
                ]})
        elif "creator propose" in body:
            payload = tool_call_answer(
                "call_1", "propose_changes",
                {"operations": [{"op": "set_title", "title": "New Title"}]})
        else:
            payload = text_answer("Hello there.")
        self.wfile.write(payload.encode("utf-8"))


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 18081
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
