# Built-in chat UI

[← README](../README.md)

Open `/` for the chat UI. The release archive includes the HTML and assets
in `chat/`. The router loads them from disk and serves assets under
`/chat/` without a separate build step. For headless deployments, set
`ui.enabled: false`.

The chat displays background tool activity and renders Markdown, including
tables, code blocks, and clickable links. Enable the stall guard in Settings to get
a **Nudge** button when a request stops producing output. The timeout is
configurable and defaults to 30 seconds.

![Chat UI showing recent conversations, a Go SSE example, and the discovered topology](screens/chat-features.png)

## Web tools in chat

Enable search, news, or Wikipedia in chat settings. A model that supports
OpenAI-style function calling can request lookups and use the results in its
answer. The browser sends the requested queries directly to the enabled
providers without the llama-trunk token. Search uses DuckDuckGo Instant Answers
with a Wikipedia fallback. News uses GDELT and Hacker News.

The server enables the page reader by default if you configure at least one
[client API key](api-keys.md). **Read public web pages** is off in chat settings until you
enable it. Turning off that checkbox cancels pending reads and hides the tool
from new model requests. Set `server.page_reader: false` to disable the endpoint
for all clients. Deployments without a client token leave it disabled.

The embedded Streamable HTTP MCP endpoint is `POST /trunk/v1/mcp`. MCP
clients authenticate with the router's bearer token. The `read_web_pages`
tool reads up to four URLs concurrently and returns Markdown, source URLs,
and links. Each batch has an eight-second deadline, with a 512 KiB input
limit and an 8 KiB Markdown limit per page. The reader accepts public
HTTP(S) URLs on default ports. It blocks private destinations on redirects
and sends no browser cookies or router credentials to sites. Pages that
require client-side JavaScript rendering need a separate browser tool.

## Attach files

Use **Attach files** to select local files, or paste an image into the
composer. Choose **Send as** for each attachment before sending. The browser
can send PDF pages as images to a vision model, including pages from scanned
documents. Select up to four consecutive pages per PDF attachment, or choose
**Text** to use the selectable text when present. Text files can be sent as
text as well.

**Original file** sends a file content part to the selected backend. Choose
this option for backends that accept the selected file type. Sent attachments
are stored with the chat in the browser and can be reused after a reload.
If the backend rejects the first request before replying, the composer keeps
the attachments available so you can change the sending mode or backend.

## Copy chat messages and inspect requests

Use the copy icon beside a message for its readable text. The source icon
beside a sent message or reply shows the actual request and response bodies
seen by the browser, including tool definitions, streaming events, and
follow-up requests for tool calls. Choose JSON, YAML, or Raw. Copy either body
or both in the selected format. Raw preserves the original body text.
Sources are saved in the browser with the chat. Request headers are excluded.

Use the conversation icon to view or copy the whole chat as text, JSON, or
YAML. This view includes messages and attachment details. Use a message's
source icon to inspect the actual attachment data sent to the backend.

## Live voice

Select a model and click the waveform button beside **Attach files**.
Allow microphone access over HTTPS or localhost. Speak normally, interrupt
a reply by speaking again, or choose **Mute**. **End voice** or Escape
stops capture and closes the session. Assistant captions appear when
the backend sends them. The session starts without the text chat history
and does not save audio or captions to that history.

The backend needs [Realtime WebSocket](endpoints.md#realtime-websocket)
support with `session.update`, 24 kHz mono PCM16 input and output, and
server-side voice activity detection. The model picker marks models that
advertise `realtime: true`, `capabilities.realtime: true` or a capabilities
list containing `realtime`. An explicit false disables the button. When
metadata is absent, you can still try connecting. Voice works independently
of `ui.transcription_model`. Deploy `chat/assets/voice.js` with the chat UI.

## Speech to text in chat

Set `ui.transcription_model` to a model ID such as
`speech/whisper-large-v3-turbo`. Configure `speech` as a [named node](routing.md#node-parameters)
pointing to a backend that offers `POST /v1/audio/transcriptions`. For a
model served by `default`, use its bare ID. The model ID must match what
your backend accepts after the router strips the node prefix.

The chat can upload an audio file or record from the microphone and add
the transcript to the draft. Recording requires HTTPS or localhost and
a supported browser. Audio is sent to this router when you select a file
or stop a recording. Leave the setting empty to hide these controls.