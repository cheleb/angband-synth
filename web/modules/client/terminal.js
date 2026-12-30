// A command in an agent (plan, step 10c): xterm.js, and a WebSocket to our server speaking angband.exec.v1
// (api/exec.md), which our server opens on angband-api with the user's token. This page has a policy of its own:
// xterm.js writes <style> elements. Plain JavaScript: xterm.js is a JavaScript library, and this is its glue.
import { Terminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import "./terminal.css";

// Every frame is binary; its first byte is the channel.
const STDIN = 0;
const STDOUT = 1;
const STDERR = 2;
const RESIZE = 3;
const EXIT = 4;
const PROTOCOL = "angband.exec.v1";
// Our server refuses a frame of more than 64 KiB: a long paste goes in several.
const MOST = 16384;

const name = decodeURIComponent(location.pathname.split("/")[2] || "");
// The agent's harness, or a shell. Its name is for the title only: angband-api knows which one the agent runs.
const harness = new URLSearchParams(location.search).get("harness");
const what = harness === null ? "bash" : /^[a-z0-9-]{1,63}$/.test(harness) ? harness : "its harness";
const state = document.getElementById("state");
document.title = `${what} in ${name}`;
document.getElementById("what").textContent = `${what} in ${name}`;
document.getElementById("back").href = `/agents/${encodeURIComponent(name)}`;

const term = new Terminal({ cursorBlink: true, scrollback: 5000 });
const fit = new FitAddon();
term.loadAddon(fit);
const box = document.getElementById("terminal");
term.open(box);
fit.fit();
term.focus();

const encoder = new TextEncoder();
let running = false;
let ended = false;
const say = (text) => (state.textContent = text);

const scheme = location.protocol === "https:" ? "wss:" : "ws:";
const query = new URLSearchParams({ ...(harness === null ? { command: "bash" } : { harness: "true" }), cols: term.cols, rows: term.rows });
const ws = new WebSocket(`${scheme}//${location.host}/api/agents/${encodeURIComponent(name)}/terminal?${query}`, PROTOCOL);
ws.binaryType = "arraybuffer";
say("Opening…");

const send = (channel, payload) => {
  if (ws.readyState !== WebSocket.OPEN) return;
  for (let at = 0; at < Math.max(payload.length, 1); at += MOST) {
    const part = payload.subarray(at, at + MOST);
    const frame = new Uint8Array(part.length + 1);
    frame[0] = channel;
    frame.set(part, 1);
    ws.send(frame);
  }
};

ws.onopen = () => {
  if (ws.protocol !== PROTOCOL) {
    ws.close();
    say(`The server doesn't speak ${PROTOCOL}`);
    return;
  }
  running = true;
  say("Running");
};

ws.onmessage = (event) => {
  const bytes = new Uint8Array(event.data);
  if (bytes[0] === STDOUT || bytes[0] === STDERR) {
    term.write(bytes.subarray(1)); // xterm.js puts UTF-8 cut between frames back together
  } else if (bytes[0] === EXIT) {
    ended = true;
    running = false;
    const end = JSON.parse(new TextDecoder().decode(bytes.subarray(1)));
    say(end.problem ? end.problem.detail || end.problem.title : `Ended, exit code ${end.code}`);
  }
};

ws.onclose = (event) => {
  running = false;
  term.options.disableStdin = true;
  if (!ended) say(event.code === 1008 ? "Signed out: the command ended" : "The connection was lost: the command ended");
};

term.onData((data) => send(STDIN, encoder.encode(data)));
term.onBinary((data) => send(STDIN, Uint8Array.from(data, (c) => c.charCodeAt(0) & 0xff)));
term.onResize(({ cols, rows }) => send(RESIZE, encoder.encode(JSON.stringify({ cols, rows }))));
new ResizeObserver(() => fit.fit()).observe(box);

// Closing the tab ends the command, as closing a terminal does.
window.addEventListener("beforeunload", (event) => {
  if (running) event.preventDefault();
});
