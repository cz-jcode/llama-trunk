// Spoken chat also packages these blocks as WAV at the context sample rate.
// The Realtime session uses a 24 kHz AudioContext. Send 40 ms of mono PCM16
// per message and leave the output silent to avoid microphone feedback.
class VoiceCapture extends AudioWorkletProcessor {
  constructor() {
    super();
    this.samples = new DataView(new ArrayBuffer(1920));
    this.offset = 0;
  }
  process(inputs) {
    const input = inputs[0][0];
    if (!input) return true;
    for (const sample of input) {
      this.samples.setInt16(
        this.offset,
        Math.max(-32768, Math.min(32767, sample * 32768)),
        true
      );
      this.offset += 2;
      if (this.offset === this.samples.byteLength) {
        this.port.postMessage(this.samples.buffer);
        this.offset = 0;
      }
    }
    return true;
  }
}
registerProcessor("voice-capture", VoiceCapture);
