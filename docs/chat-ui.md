# Built-in chat UI

[← README](../README.md)

Open `/` for the chat UI. The release archive includes the HTML and assets
in `chat/`. The router loads them from disk and serves assets under
`/chat/` without a separate build step. For headless deployments, set
`ui.enabled: false`.

The chat opens in dark mode by default. Use the sun, monitor, or moon in the
top bar to choose light mode, follow your system settings, or use dark mode.
You can also change the theme in **Settings → Theme**.

![New chat in the default dark theme](screens/chat-dark.png)

The chat displays background tool activity and renders Markdown, including
tables, code blocks, and clickable links. Enable the stall guard in Settings to get
a **Nudge** button when a request stops producing output. The timeout is
configurable and defaults to 30 seconds.

## Token charts

Use the chart button below the message field or **Settings → Token charts**.
Charts start hidden. The browser remembers both chart visibility and theme.

The blue **Prefill** curve shows input tokens and the teal **Generation**
curve shows output tokens. Each point groups requests completed in a
ten-second interval. The latest point also previews counts reported by
active streams. Hover over the chart to see the time and token count.

The screenshots below use sample conversations and token counts.

![Dark chat with token charts and an example embedding request](screens/chat-dark-charts.png)

[Settings in dark mode](screens/chat-dark-settings.png) ·
[Mobile chat with charts](screens/chat-dark-mobile.png) ·
[Topology example](screens/chat-features.png)

## Web tools in chat

Enable search, news, or Wikipedia in chat settings. A model that supports
OpenAI-style function calling can request lookups and use the results in its
answer. The browser sends the requested queries directly to the enabled
providers without the llama-trunk token. Search uses DuckDuckGo Instant Answers
with a Wikipedia fallback. News uses GDELT and Hacker News.

When web tools are enabled, the chat prepends a briefing to the system prompt:
it lists the available tools, their parameters, and how to call them, so a
backend system prompt cannot make the model claim the tools do not exist.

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

Use **Attach files** (plus icon, Alt+A) to select local files, or paste an image into the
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

Select a compatible model and click **Model · Realtime**.
Allow microphone access over HTTPS or localhost. Speak normally, interrupt
a reply by speaking again, or choose **Mute**. **End voice** or Escape
stops capture and closes the session. Assistant captions appear when
the backend sends them. The session starts without the text chat history
and does not save audio or captions to that history.

The backend needs [Realtime WebSocket](endpoints.md#realtime-websocket)
support with `session.update`, 24 kHz mono PCM16 input and output, and
server-side voice activity detection. The UI shows the button only when
the selected entry in `/v1/models` explicitly reports `realtime: true`,
`capabilities.realtime: true` or a capabilities list containing `realtime`.
An audio modality alone does not establish Realtime support. This check
does not open a session or change routing for external WebSocket clients.
Deploy `chat/assets/voice.js` with the chat UI.

## Spoken chat via trunk

[Set up voice services](voice.md) to use Parakeet or Whisper with
Supertonic 3 or Piper. The browser needs microphone permission,
MediaRecorder and Web Audio on HTTPS or localhost.

Choose a regular text model and click **Voice chat** (beta), the speech
bubble with a waveform. Hover over it to see the route through the three
models. This mode works without a Realtime backend.

1. **Speak.** After roughly 0.8 seconds of detected speech the browser
   sends a WAV preview to the transcription server. **Hearing** shows provisional text.
   During speech the browser sends at most one preview every 1.5 seconds,
   covering up to the last eight seconds. Only one preview runs at a time.
2. **Pause or click Send voice.** After 300 ms of silence the browser
   starts finalizing the phrase while it waits for the question pause.
   If you continue speaking, the server receives only the next phrase.
   When the question ends, the browser uses the completed phrases or
   waits for the pending result. Only the final transcript goes to the
   text model. The draft and pending attachments stay separate.
3. **Listen or interrupt.** Piper starts reading complete sentences while
   the model generates the reply. The microphone stays active. Speaking
   during generation or playback stops the reply and starts a new recording.
   Otherwise recording resumes when playback ends. Both messages stay
   in chat. Click the red stop icon or press Escape to release the microphone.

In Settings, **Question pause** sets the silence interval in milliseconds
for the next question. The default is 1200. Set it to 0 for manual sending.
A server setting of `ui.speech_silence_ms: 0` forces manual sending even
if the browser has a saved interval. Manual sending still allows previews.
Lower **Voice sensitivity** or use headphones if speaker echo interrupts
replies. These controls apply only to spoken chat via trunk.

Deploy `chat/assets/voice.js` with the HTML for incremental transcription.
For continuous speech, once a preview covers at least five seconds of
a phrase, the next request can reuse it with three seconds of overlapping
audio. The browser requires a unique match of at least three words.
If the match is uncertain, it transcribes the current phrase again.
A short single phrase may still need a full pass during the pause.

Sending mid-speech, setting a pause shorter than 300 ms, missing AudioWorklet
support or a failed transcription can trigger a full recording upload.
For the lowest delay with manual sending, pause briefly before clicking
**Send voice**. Preview requests also consume backend time.

Both voice modes ask the model for natural, concise answers, usually one to
three sentences. Typed requests keep the original system prompt. With
`ui.speech_model` configured, the **Read aloud** button also plays individual
messages without opening the microphone.

### Speech synthesis

During spoken chat, use the voice selector beside the microphone meter
to change voices without stopping the conversation. The current sentence
finishes in its original voice. The next synthesis request uses your new
selection. The inline selector disappears when you end the conversation.

**Settings → Speech model and voice** shares the same selection, including
for **Read aloud**. Both controls require at least two configured choices.
The browser remembers your selection.

Available voices depend on the selected model and the styles installed
on its server. See [Switch voices](voice.md#switch-voices) to configure the
list or [download Supertonic voices](voice.md#download-supertonic-voices).

## Speech to text in chat

Set `ui.transcription_model` to a model ID such as
`speech/parakeet-tdt-0.6b-v3`. Configure `speech` as a [named node](routing.md#node-parameters)
pointing to a backend that offers `POST /v1/audio/transcriptions`. For a
model served by `default`, use its bare ID. The model ID must match what
your backend accepts after the router strips the node prefix.

Use **Upload audio** (Alt+U), the file icon with a waveform, or the
microphone (Alt+M) to add a transcript to the draft. Recording requires HTTPS or localhost and
a supported browser. Audio is sent to this router when you select a file
or stop a recording. Leave the setting empty to hide these controls.
