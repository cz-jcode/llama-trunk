// Run with node --test tests/voice.test.mjs (Node 20+).
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

const html = readFileSync(new URL("../chat/chat.html", import.meta.url), "utf8");
const script = html.split("<script>")[1].split("</script>")[0];
new vm.Script(script);
const helpers = script.slice(script.indexOf("function speechOffset"), script.indexOf("function createMicrophoneMeter"));

test("a click cannot submit a question and zero pause stays manual", () => {
  const ui = vm.createContext({ $: () => ({ value: "50" }) });
  vm.runInContext(helpers, ui);
  for (const pause of [0, 1200]) {
    let sent = 0, heard = 0;
    const frame = ui.detectEndOfSpeech(pause, () => sent++, () => heard++);
    for (let ms = 0; ms < 5000; ms += 60) {
      frame(ms, ms < 120 || (ms >= 1800 && ms < 2400) ? -20 : -70);
      if (ms < 1800) assert.equal(heard, 0);
      if (ms < 3500) assert.equal(sent, 0);
    }
    assert.ok(heard > 0);
    assert.equal(sent, pause ? 1 : 0);
  }
});

async function capture() {
  const port = { close() {} };
  const requests = [];
  const node = { port, connect() { return this; }, disconnect() {} };
  const audio = { sampleRate: 24000, audioWorklet: { addModule() {} }, createMediaStreamSource: () => node };
  const ui = vm.createContext({
    AbortController, File, FormData, token: () => "",
    AudioWorkletNode: class { constructor() { return node; } },
    fetch: (_, options) => new Promise(resolve => requests.push({ ...options, resolve })),
  });
  vm.runInContext(helpers, ui);
  const seen = [];
  const live = ui.createLiveTranscriber({ audio }, "speech/whisper", text => seen.push(text));
  await Promise.resolve();
  function feed(count) {
    for (let i = 0; i < count; i++) port.onmessage({ data: new ArrayBuffer(1920) });
  }
  function respond(text) {
    requests.at(-1).resolve(Response.json({ text }));
    return new Promise(resolve => setImmediate(resolve));
  }
  return { live, feed, respond, requests, seen, audio };
}

test("preview WAV is bounded, single-flight and cancellable", async () => {
  const { live, feed, requests, seen, audio } = await capture();
  feed(5);
  assert.equal(requests.length, 0);
  live.speech();
  feed(16);
  await Promise.resolve();
  assert.equal(requests.length, 1);
  live.speech();
  feed(250);
  assert.equal(requests.length, 1);
  requests[0].resolve(Response.json({ text: "first" }));
  await new Promise(resolve => setImmediate(resolve));
  feed(24);
  assert.equal(requests.length, 1);
  live.speech();
  feed(1);
  await Promise.resolve();
  assert.equal(requests.length, 2);
  const wav = Buffer.from(await requests[1].body.get("file").arrayBuffer());
  assert.equal(wav.toString("ascii", 0, 4), "RIFF");
  assert.equal(wav.readUInt32LE(24), audio.sampleRate);
  assert.equal(wav.readUInt32LE(40), 8 * audio.sampleRate * 2);
  assert.equal(wav.length, wav.readUInt32LE(40) + 44);
  live.abort();
  assert.ok(requests[1].signal.aborted);
  requests[1].resolve(Response.json({ text: "late" }));
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(seen, ["first"]);
});

test("speech after a pause sends only new samples and preserves repeated phrases", async () => {
  const { live, feed, requests, respond } = await capture();
  feed(5);
  live.speech();
  feed(14);
  live.pause();
  live.pause();
  await Promise.resolve();
  assert.equal(requests[0].body.get("file").name, "phrase.wav");
  feed(10);
  live.speech();
  feed(12);
  live.pause();
  const result = live.finish();
  assert.equal(requests.length, 1);
  await respond("Try again.");
  assert.equal(requests.length, 2);
  assert.equal(requests[1].body.get("file").size, 44 + 22 * 1920);
  await respond("Try again.");
  assert.equal(await result, "Try again. Try again.");
  assert.equal(requests.length, 2);
});

test("long speech uses a three-second overlap and retries an uncertain match", async () => {
  for (const match of [true, false]) {
    const { live, feed, requests, respond } = await capture();
    feed(5);
    live.speech();
    feed(16);
    await Promise.resolve();
    await respond("What");
    feed(110);
    live.speech();
    feed(1);
    await Promise.resolve();
    await respond("What is the capital of France?");
    feed(25);
    live.pause();
    const result = live.finish();
    await Promise.resolve();
    assert.equal(requests[2].body.get("file").size, 44 + (75 + 25) * 1920);
    await respond(match ? "Capital of France and Spain?" : "France and Spain?");
    if (!match) {
      assert.equal(requests[3].body.get("file").size, 44 + 157 * 1920);
      await respond("What is the capital of France and Spain?");
    }
    assert.equal(await result, "What is the capital of France and Spain?");
    assert.equal(requests.length, match ? 3 : 4);
  }
});

test("manual send while speaking and empty phrase results require the recording", async () => {
  for (const pause of [true, false]) {
    const { live, feed, respond } = await capture();
    feed(5);
    live.speech();
    feed(10);
    if (pause) {
      live.pause();
      await Promise.resolve();
      await respond("");
    }
    assert.equal(await live.finish(), "");
  }
});

test("speech playback preserves a margin before the earliest audible channel", () => {
  const ui = vm.createContext({});
  vm.runInContext(helpers, ui);
  const channels = [new Float32Array(800), new Float32Array(800)];
  const buffer = { length: 800, sampleRate: 1000, numberOfChannels: 2, getChannelData: i => channels[i] };
  assert.equal(ui.speechOffset(buffer), 0);
  channels[0][600] = 0.1;
  channels[1][500] = -0.1;
  assert.equal(ui.speechOffset(buffer), 0.45);
  channels[0][10] = 0.1;
  assert.equal(ui.speechOffset(buffer), 0);
});

test("spoken prompts use the current output voice and leave typed prompts unchanged", () => {
  const ui = vm.createContext({});
  vm.runInContext(script.slice(script.indexOf("const voiceInstructions"), script.indexOf("const voicePanel")), ui);
  const prompt = "Answer in Czech.";
  const first = ui.chatInstructions(prompt, {
    content: "supertonic/supertonic-3", dataset: { voice: "M1", description: "Higher male, varied pitch" },
  });
  assert.ok(first.startsWith(prompt));
  assert.match(first, /one to three short sentences/);
  assert.ok(first.includes('"model":"supertonic/supertonic-3","voice":"M1","description":"Higher male, varied pitch"'));
  const next = ui.chatInstructions(prompt, { content: "piper/default", dataset: {} });
  assert.ok(next.includes('"model":"piper/default","voice":"default"'));
  assert.doesNotMatch(next, /M1|description|undefined/);
  assert.equal(ui.chatInstructions(prompt), prompt);
  assert.equal(ui.chatInstructions(""), "");
});

test("read-aloud cancels pending synthesis without resetting the new voice player", async () => {
  const requests = [];
  const ui = vm.createContext({
    AbortController, window: { addEventListener() {} }, headers: () => ({}),
    speech: { content: "speaker/default", dataset: {} },
    AudioContext: class { close() {} },
    fetch: (_, options) => new Promise((resolve, reject) => {
      requests.push(options.signal);
      options.signal.addEventListener("abort", () => reject(options.signal.reason));
    }),
  });
  vm.runInContext(script.slice(script.indexOf("let ttsPlayer"), script.indexOf("function messageAction")), ui);
  const button = () => ({ setAttribute(_, value) { this.pressed = value; } });
  const a = button(), b = button();
  const first = ui.speakMessage({ content: "First" }, a);
  const second = ui.speakMessage({ content: "Second" }, b);
  await first;
  assert.ok(requests[0].aborted);
  assert.equal(a.pressed, "false");
  assert.equal(b.pressed, "true");
  await ui.speakMessage({ content: "Second" }, b);
  await second;
  assert.ok(requests[1].aborted);
  assert.equal(b.pressed, "false");
});
