"""Loopback-only OpenAI transcription endpoint for the local Parakeet model."""

import argparse
import shutil
import subprocess  # nosec B404
from pathlib import Path

import numpy as np
import onnx_asr
import onnxruntime as ort
from flask import Flask, jsonify, request
from waitress import serve

MODEL = "parakeet-tdt-0.6b-v3"
MODEL_DIR = Path(__file__).resolve().parents[1] / ".build" / "models" / MODEL
RATE = 16000
# This ONNX export accepts at most 6,399,999 samples.
MAX_SECONDS = 400


def decode(data):
    result = subprocess.run(  # nosec B603
        [
            "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "pipe",
            "-i", "pipe:0", "-map", "0:a:0", "-t", str(MAX_SECONDS),
            "-ac", "1", "-ar", str(RATE), "-f", "f32le", "pipe:1",
        ],
        input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30,
        check=True,
    )
    return np.frombuffer(result.stdout, dtype="<f4")


def create_app(model):
    app = Flask(__name__)
    app.config["MAX_CONTENT_LENGTH"] = 26_000_000

    @app.get("/health")
    def health():
        return {"status": "ok"}

    @app.post("/v1/audio/transcriptions")
    @app.post("/audio/transcriptions")
    def transcribe():
        if request.form.get("model") != MODEL:
            return jsonify(error={"message": f"Expected model {MODEL}"}), 400
        fmt = request.form.get("response_format", "json")
        if fmt not in ("json", "text"):
            return jsonify(error={"message": "Use json or text output"}), 400
        file = request.files.get("file")
        if file is None:
            return jsonify(error={"message": "Missing audio file"}), 400
        try:
            samples = decode(file.read())
        except subprocess.SubprocessError:
            return jsonify(error={"message": "Could not decode audio"}), 400
        if samples.size < RATE // 10:
            return jsonify(error={"message": "Audio is too short"}), 400
        if samples.size >= RATE * MAX_SECONDS:
            return jsonify(error={"message": "Audio must be shorter than 400 seconds"}), 413
        text = model.recognize(samples, sample_rate=RATE).strip()
        if fmt == "text":
            return text, 200, {"Content-Type": "text/plain; charset=utf-8"}
        return jsonify(text=text)

    return app


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8095)
    parser.add_argument("--model-dir", type=Path, default=MODEL_DIR)
    args = parser.parse_args()
    if not shutil.which("ffmpeg"):
        parser.error("Install ffmpeg and put it on PATH")
    if not args.model_dir.is_dir():
        parser.error("Missing model directory. Run ./download-models.sh parakeet")
    options = ort.SessionOptions()
    options.intra_op_num_threads = 4
    model = onnx_asr.load_model(
        "nemo-" + MODEL, path=args.model_dir, quantization="int8",
        sess_options=options, providers=["CPUExecutionProvider"],
    )
    print(f"Serving {MODEL} on 127.0.0.1:{args.port}", flush=True)
    serve(create_app(model), host="127.0.0.1", port=args.port, threads=1,
          max_request_body_size=26_000_000)
