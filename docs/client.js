const statusElement = document.getElementById("status");
const downloadButton = document.getElementById("download");
const progressElement = document.getElementById("progress");
const MAX_FILE_SIZE = 2_000_000_000_000;
const MAX_RESPONSE_HEADER_SIZE = 64 * 1024;
const HEADER_SAFE_TOKEN = /^[\x21-\x7e]+$/;
let wasmPromise;
let downloading = false;

function setStatus(text) {
  statusElement.textContent = text;
}

function parseShare() {
  const fragment = location.hash.slice(1);
  const queryStart = fragment.indexOf("?");
  if (queryStart <= 0 || queryStart === fragment.length - 1) return null;
  let address;
  try {
    address = decodeURIComponent(fragment.slice(0, queryStart)).trim();
  } catch {
    return null;
  }
  if (!address) return null;
  const query = new URLSearchParams(fragment.slice(queryStart + 1));
  const token = query.get("token") || "";
  const name = (query.get("name") || "tailtransfert-download")
    .replace(/[\x00-\x1f\x7f]/g, "_")
    .split(/[\\/]/)
    .pop() || "tailtransfert-download";
  return { address, token, name };
}

function shareProblem(share) {
  if (!share) return "Incomplete link: the share address is missing.";
  if (!HEADER_SAFE_TOKEN.test(share.token)) {
    return "This link is invalid or predates authenticated transfers. Ask the sender for a new link.";
  }
  return "";
}

function hasFilePicker() {
  return typeof window.showSaveFilePicker === "function";
}

function formatBytes(bytes) {
  const units = ["B", "KB", "MB", "GB", "TB"];
  let unit = 0;
  let value = bytes;
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000;
    unit++;
  }
  return unit === 0 ? `${bytes} B` : `${value.toFixed(1)} ${units[unit]}`;
}

async function loadTailcat() {
  const response = await fetch("main.wasm.gz");
  if (!response.ok) throw new Error(`Tailcat client unavailable (HTTP ${response.status})`);
  const wasm = response.body.pipeThrough(new DecompressionStream("gzip"));
  const ready = new Promise((resolve) => { globalThis.onTailcatReady = resolve; });
  const go = new Go();
  const module = await WebAssembly.instantiateStreaming(
    new Response(wasm, { headers: { "Content-Type": "application/wasm" } }),
    go.importObject,
  );
  go.run(module.instance);
  await ready;
}

function ensureTailcat() {
  if (!wasmPromise) wasmPromise = loadTailcat();
  return wasmPromise;
}

function findHeaderEnd(data) {
  for (let i = 0; i + 3 < data.length; i++) {
    if (data[i] === 13 && data[i + 1] === 10 && data[i + 2] === 13 && data[i + 3] === 10) return i;
  }
  return -1;
}

async function readResponseHead(conn) {
  let data = new Uint8Array();
  let end = -1;
  while (end < 0) {
    const chunk = await conn.read();
    if (chunk === null) throw new Error("The sender closed the connection before responding.");
    if (data.length + chunk.length > MAX_RESPONSE_HEADER_SIZE) throw new Error("HTTP response is too large.");
    const combined = new Uint8Array(data.length + chunk.length);
    combined.set(data);
    combined.set(chunk, data.length);
    data = combined;
    end = findHeaderEnd(data);
  }
  const lines = new TextDecoder("latin1").decode(data.subarray(0, end)).split("\r\n");
  const status = lines.shift().match(/^HTTP\/\d(?:\.\d)? (\d{3})/);
  if (!status) throw new Error("Invalid HTTP response.");
  const headers = {};
  for (const line of lines) {
    const colon = line.indexOf(":");
    if (colon <= 0) continue;
    const name = line.slice(0, colon).trim().toLowerCase();
    if (name === "content-length" && Object.hasOwn(headers, name)) {
      throw new Error("Duplicate Content-Length header.");
    }
    headers[name] = line.slice(colon + 1).trim();
  }
  return { status: Number(status[1]), headers, body: data.subarray(end + 4) };
}

function requireStatus(response, expected) {
  if (response.status !== expected) throw new Error(`The sender responded with HTTP ${response.status}.`);
}

function parseContentLength(headers) {
  const text = headers["content-length"];
  if (!text || !/^\d+$/.test(text) || text.length > 13) {
    throw new Error("The sender did not declare a valid file size.");
  }
  const length = Number(text);
  if (!Number.isSafeInteger(length) || length > MAX_FILE_SIZE) {
    throw new Error("The file exceeds the 2 TB limit.");
  }
  return length;
}

async function sendControl(conn, path, token) {
  const request = new TextEncoder().encode(
    `POST ${path} HTTP/1.1\r\nHost: tailtransfert\r\nAuthorization: Bearer ${token}\r\nContent-Length: 0\r\n\r\n`,
  );
  await conn.write(request);
  const response = await readResponseHead(conn);
  if (response.body.length !== 0) throw new Error("Unexpected response body.");
  requireStatus(response, 204);
}

async function notifyFailure(share) {
  let conn;
  try {
    conn = await tailcatDial({
      addr: share.address,
      derpMapURL: "https://tailcat.dev/derpmap.json",
      port: 80,
    });
    await sendControl(conn, "/failed", share.token);
  } catch {
  } finally {
    if (conn) conn.close();
  }
}

function resetButton() {
  progressElement.hidden = true;
  progressElement.removeAttribute("value");
  downloading = false;
  downloadButton.disabled = false;
}

async function downloadFile() {
  if (downloading) return;
  const share = parseShare();
  const problem = shareProblem(share);
  if (problem) {
    setStatus(problem);
    return;
  }
  if (!hasFilePicker()) {
    downloadButton.disabled = true;
    setStatus("Direct disk saving requires desktop Chrome, Edge, or Chromium.");
    return;
  }

  downloading = true;
  downloadButton.disabled = true;
  progressElement.hidden = false;
  progressElement.removeAttribute("value");

  let savePicker;
  try {
    savePicker = window.showSaveFilePicker({ suggestedName: share.name });
  } catch (error) {
    resetButton();
    setStatus(`Download failed: ${error.message}`);
    return;
  }

  let fileHandle;
  try {
    fileHandle = await savePicker;
  } catch (error) {
    resetButton();
    if (error.name === "AbortError") setStatus("Ready to download the file.");
    else setStatus(`Download failed: ${error.message}`);
    return;
  }

  let writer;
  let fileClosed = false;
  let conn;
  let ownsAttempt = false;
  let total = 0;
  let bodyRead = 0;
  let saved = 0;
  let confirmed = false;
  let fileSaved = false;

  try {
    writer = await fileHandle.createWritable();
    setStatus("Connecting to the sender…");
    conn = await tailcatDial({
      addr: share.address,
      derpMapURL: "https://tailcat.dev/derpmap.json",
      port: 80,
    });

    const get = new TextEncoder().encode("GET / HTTP/1.1\r\nHost: tailtransfert\r\n\r\n");
    await conn.write(get);
    const head = await readResponseHead(conn);
    requireStatus(head, 200);
    ownsAttempt = true;
    total = parseContentLength(head.headers);
    progressElement.value = 0;
    setStatus(`Receiving ${formatBytes(total)}…`);

    const writeChunk = async (chunk) => {
      if (chunk.length === 0) return;
      if (bodyRead + chunk.length > total) throw new Error("The received file exceeds the declared size.");
      bodyRead += chunk.length;
      await writer.write(chunk);
      saved += chunk.length;
      const percent = total === 0 ? 0 : Math.min(99, Math.floor((100 * saved) / total));
      progressElement.value = percent;
      setStatus(`Saved ${formatBytes(saved)} of ${formatBytes(total)} (${percent}%)`);
    };

    await writeChunk(head.body);
    while (bodyRead < total) {
      const chunk = await conn.read();
      if (chunk === null) throw new Error("The sender closed the connection before sending the whole file.");
      await writeChunk(chunk);
    }
    if (saved !== total) throw new Error("Only part of the file was saved.");

    await writer.close();
    fileClosed = true;
    fileSaved = true;
    progressElement.value = 100;
    setStatus("File saved. Confirming to the sender…");

    await sendControl(conn, "/complete", share.token);
    confirmed = true;
    await conn.closeWrite();
    while ((await conn.read()) !== null) {}
    setStatus(`Saved: ${share.name} (${formatBytes(total)}).`);
  } catch (error) {
    if (writer && !fileClosed) {
      try { await writer.abort(); } catch {}
    }
    if (conn) {
      conn.close();
      conn = undefined;
    }
    if (ownsAttempt && !confirmed) await notifyFailure(share);
    if (fileSaved) {
      if (confirmed) setStatus(`Saved: ${share.name} (${formatBytes(total)}).`);
      else setStatus(`File saved, but the sender was not notified: ${error.message}`);
    } else {
      progressElement.hidden = true;
      setStatus(`Download failed: ${error.message}`);
    }
  } finally {
    downloading = false;
    downloadButton.disabled = fileSaved;
  }
}

async function preparePage() {
  if (downloading) return;
  const share = parseShare();
  const problem = shareProblem(share);
  if (problem) {
    downloadButton.disabled = true;
    setStatus(problem);
    return;
  }
  if (!hasFilePicker()) {
    downloadButton.disabled = true;
    setStatus("Direct disk saving requires desktop Chrome, Edge, or Chromium.");
    return;
  }
  const expectedHash = location.hash;
  downloadButton.disabled = true;
  setStatus("Loading the Tailcat client…");
  try {
    await ensureTailcat();
    if (location.hash !== expectedHash || downloading) return;
    downloadButton.disabled = false;
    setStatus(`Ready to save ${share.name}.`);
  } catch (error) {
    setStatus(`Could not prepare the download: ${error.message}`);
  }
}

downloadButton.addEventListener("click", downloadFile);
window.addEventListener("hashchange", preparePage);
preparePage();
