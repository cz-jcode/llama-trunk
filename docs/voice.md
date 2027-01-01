# Set up spoken chat

[← README](../README.md) · [Using voice chat](chat-ui.md#spoken-chat-via-trunk) · [Audio API](endpoints.md#audio-transcription)

Use your existing chat model for the conversation. Parakeet transcribes the
microphone, the selected chat model answers, and Supertonic or Piper reads
the answer. The audio services in this guide run on CPU. The browser sends
requests to llama-trunk and needs only the router's client token.

| Task | Model ID sent to the router | Local port |
| --- | --- | --- |
| Transcribe speech | `speech/parakeet-tdt-0.6b-v3` | 8095 |
| Speak with Supertonic 3 | `supertonic/supertonic-3` | 8097 |
| Speak with Piper | `piper/default` | 8096 |
| Optional Whisper alternative | `whisper/whisper-small` | 8098 |

For [native Realtime voice](chat-ui.md#live-voice), select a model that
supports the Realtime WebSocket API. That mode handles its own audio.

## Install local services

Start with the [quick start](../README.md#quick-start) and a working text
model. These Bash commands use Linux paths. Run them from the repository
root or the extracted release directory. Install `uv`, `ffmpeg` and the
Hugging Face CLI (`hf`) on the host running the local services. If a service
already runs behind a proxy, skip its installation and point the
[node URL](routing.md#backend-selection) at the proxy. Omit `exec` for that node.

Download only the audio models used below. The first command previews
the download. The second saves the files under `.build/models/`.

```bash
./download-models.sh --dry-run parakeet supertonic piper
./download-models.sh parakeet supertonic piper
```

With no arguments, [download-models.sh](../download-models.sh) also downloads
Whisper variants and a Qwen text model. The pipeline can use the chat model
you already have. If you set `MODEL_DIR`, adjust each service's model path
in the YAML as well.

Create each environment once. For an existing environment, run just the
corresponding install command.

```bash
uv venv --python 3.12 .build/parakeet-venv
uv pip install --python .build/parakeet-venv/bin/python -r scripts/parakeet-requirements.txt

uv venv --python 3.12 .build/supertonic-venv
uv pip install --python .build/supertonic-venv/bin/python 'supertonic[serve]==1.3.1'

uv venv --python 3.12 .build/piper-venv
uv pip install --python .build/piper-venv/bin/python 'piper-tts[http]==1.9.3'
```

## Configure the router

Merge the following settings into `config.yaml`. Keep your existing `server`,
UI paths and text backend. The example uses the quick start's `default`.
If your active topology already has `nodes`, append the new entries to that
list. The [example configuration](../config.example.yaml) ships with voice
nodes disabled, so enable or replace those entries instead of adding duplicates.

```yaml
ui:
  html: chat/chat.html
  assets: chat/assets
  transcription_model: speech/parakeet-tdt-0.6b-v3
  speech_model: supertonic/supertonic-3
  speech_voice: M1
  speech_description: "Higher male, varied pitch"
  speech_options:
    - {model: supertonic/supertonic-3, voice: M2, description: "Deep male, moderate pace"}
    - {model: supertonic/supertonic-3, voice: M3, description: "Low male, brisk"}
    - {model: supertonic/supertonic-3, voice: M4, description: "Mid male, steady"}
    - {model: supertonic/supertonic-3, voice: M5, description: "Deep male, slow and steady"}
    - {model: supertonic/supertonic-3, voice: F1, description: "Mid female, measured"}
    - {model: supertonic/supertonic-3, voice: F2, description: "High female, brisk and varied"}
    - {model: supertonic/supertonic-3, voice: F3, description: "Lower female, slow"}
    - {model: supertonic/supertonic-3, voice: F4, description: "High female, fast and steady"}
    - {model: supertonic/supertonic-3, voice: F5, description: "Low female, moderate pace"}
    - {model: piper/default, voice: en_US-ryan-medium, description: "Ryan, English"}
    - {model: piper/default, voice: cs_CZ-jirka-medium, description: "Jirka, Czech"}
  speech_silence_ms: 700

topologies:
  main:
    default:
      url: http://127.0.0.1:8080
    nodes:
      - name: speech
        url: http://127.0.0.1:8095
        exec: [./.build/parakeet-venv/bin/python, scripts/parakeet-server.py, --port, "8095"]
      - name: supertonic
        url: http://127.0.0.1:8097
        exec:
          - env
          - SUPERTONIC_CACHE_DIR=.build/models/supertonic-3
          - SUPERTONIC_INTRA_OP_THREADS=4
          - ./.build/supertonic-venv/bin/supertonic
          - serve
          - --model
          - supertonic-3
          - --host
          - 127.0.0.1
          - --port
          - "8097"
      - name: piper
        url: http://127.0.0.1:8096
        piper_path: /synthesize
        exec: [./.build/piper-venv/bin/python, -m, piper_tts.http_server,
               --model, en_US-ryan-medium, --data-dir, .build/models,
               --host, 127.0.0.1, --port, "8096"]
      - name: whisper
        enabled: false
        url: http://127.0.0.1:8098
        exec: [./.build/whisper.cpp/build/bin/whisper-server,
               --model, .build/models/ggml-small-q5_1.bin,
               --host, 127.0.0.1, --port, "8098",
               --inference-path, /v1/audio/transcriptions, --language, auto, --convert]
```

If you restrict `server.forward_paths`, allow `/v1/audio/transcriptions`,
`/v1/chat/completions` and `/v1/audio/speech`. Restart the router and reload
the page after editing YAML. Open the chat over HTTPS or localhost, enter
the client key and select a text model.

## Switch voices

Choose **Settings → Speech model and voice** or use the selector beside
the microphone level meter during a spoken conversation. The inline
selector disappears when the session ends. Both controls share the same
selection, including after a page reload.

Switching voices leaves the current sentence playing. The next sentence
requested from the synthesis server uses the new voice. **Read aloud**
also uses that choice. Both services stay running.

The first choice comes from `ui.speech_model` and `ui.speech_voice`.
Use `ui.speech_description` for its display hint. Add other model and voice
pairs under `ui.speech_options`, each with an optional `description`.
Spoken chat includes the selected synthesis model, voice ID and optional
description in the system prompt sent to the chat model with each question.
A mid-reply switch updates playback immediately after the current sentence.
The chat model receives the new voice details with the next question.
Typed messages and native Realtime sessions omit these details.
The example describes relative pitch and pace from short Czech and English
samples. The same voice may sound different with other text or languages.

The selectors appear when at least two distinct choices have configured
routes. To stop running a service, set `enabled: false` on its node and
restart. Disabled nodes disappear from the choices.

### Download Supertonic voices

Voice IDs depend on the model and the files installed on the synthesis
server. The chat lists configured choices without checking each voice.
A voice listed in Settings can fail if the selected server lacks its files.

Run one of these commands from the repository root with the Hugging Face
CLI (`hf`) installed.

```bash
# Existing Supertonic 3 installation, voice styles only
./download-models.sh supertonic-voices

# Fresh installation, model weights and all bundled voices
./download-models.sh supertonic
```

The default directory is `.build/models/supertonic-3/voice_styles/`.
Restart the synthesis server after adding files so it loads the new styles.
To compare voices, select a different voice and click **Read aloud** on
the same message.

## Use local Whisper instead

Install whisper.cpp with `whisper-server` at the path above, or adjust
`exec` to your build. Install ffmpeg for `--convert` and download the
multilingual Small model.

```bash
hf download ggerganov/whisper.cpp ggml-small-q5_1.bin --local-dir .build/models
```

Set `enabled: true` on `whisper`, set `ui.transcription_model` to
`whisper/whisper-small`, and restart. Set `enabled: false` on `speech`
if you want to free Parakeet's memory. To switch back, reverse those
settings and restore `speech/parakeet-tdt-0.6b-v3`.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| No voice chat button | Configure both audio models, serve the current chat assets, and use a browser with MediaRecorder and Web Audio on HTTPS or localhost. |
| No live previews | Check that `/chat/voice.js` loads. The browser can still submit a complete recording. |
| A voice service is missing from `/v1/models` | Some audio servers have no catalog. Test the [audio endpoints](endpoints.md#audio-transcription) directly. |
| A local process did not start | Check `enabled`, executable paths, ports and router startup logs. |
| The pause differs from the YAML value | Check **Settings → Question pause**. A saved browser value overrides a nonzero server default. |
