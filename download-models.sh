#!/usr/bin/env bash
# Fetch the voice pipeline models without changing the running configuration.
set -euo pipefail

root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
dest=${MODEL_DIR:-"$root/.build/models"}
usage() {
    echo "Usage: $0 [--dry-run] [all|whisper|piper|parakeet|supertonic|supertonic-voices|qwen] ..."
    echo "supertonic includes the model and voices. supertonic-voices fetches only the voice styles."
    echo "Default: all. Set MODEL_DIR to override the destination ($dest)."
}

dry_run=false
if [[ ${1:-} == --dry-run ]]; then
    dry_run=true
    shift
fi
if (($# == 0)); then set -- all; fi
for group in "$@"; do
    case "$group" in
        all|whisper|piper|parakeet|supertonic|supertonic-voices|qwen) ;;
        -h|--help) usage; exit 0 ;;
        *) usage >&2; exit 2 ;;
    esac
done
if ! command -v hf >/dev/null; then
    echo "Install the Hugging Face CLI first: pipx install huggingface_hub" >&2
    exit 1
fi

download() {
    local repo=$1 file=$2 dir=$3 name=${2##*/} cached
    if [[ -s "$dir/$name" ]]; then
        echo "Already present: $dir/$name"
        return
    fi
    echo "$repo/$file -> $dir/$name"
    if "$dry_run"; then
        hf download "$repo" "$file" --dry-run
        return
    fi
    mkdir -p "$dir"
    if [[ "$file" == */* ]]; then
        # Piper needs the voice and its JSON sidecar in the same flat directory.
        cached=$(hf download "$repo" "$file" --quiet)
        cp "$cached" "$dir/$name.part"
        mv "$dir/$name.part" "$dir/$name"
    else
        hf download "$repo" "$file" --local-dir "$dir"
    fi
}

for group in "$@"; do
    if [[ $group == all || $group == whisper ]]; then
        for model in tiny-q5_1 base-q5_1 small-q5_1 medium-q5_0 large-v3-turbo-q5_0; do
            download ggerganov/whisper.cpp "ggml-$model.bin" "$dest"
        done
    fi
    if [[ $group == all || $group == piper ]]; then
        for voice in cs_CZ-jirka en_US-ryan en_US-lessac; do
            path="${voice:0:2}/${voice%-*}/${voice#*-}/medium/$voice-medium.onnx"
            download rhasspy/piper-voices "$path" "$dest"
            download rhasspy/piper-voices "$path.json" "$dest"
        done
    fi
    if [[ $group == all || $group == parakeet ]]; then
        for file in config.json vocab.txt nemo128.onnx encoder-model.int8.onnx decoder_joint-model.int8.onnx; do
            download istupakov/parakeet-tdt-0.6b-v3-onnx "$file" "$dest/parakeet-tdt-0.6b-v3"
        done
    fi
    if [[ $group == all || $group == supertonic || $group == supertonic-voices ]]; then
        flags=(--local-dir "$dest/supertonic-3" --include 'voice_styles/*')
        if [[ $group != supertonic-voices ]]; then
            flags+=(--include 'onnx/*' --include 'LICENSE*')
        fi
        if "$dry_run"; then flags+=(--dry-run); fi
        hf download Supertone/supertonic-3 "${flags[@]}"
    fi
    if [[ $group == all || $group == qwen ]]; then
        download unsloth/Qwen3-4B-Instruct-2507-GGUF Qwen3-4B-Instruct-2507-Q4_K_M.gguf "$dest"
    fi
done
