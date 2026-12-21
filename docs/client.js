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
  if (!share) return "Link incompleto: manca l’indirizzo della condivisione.";
  if (!HEADER_SAFE_TOKEN.test(share.token)) {
    return "Questo link non è valido oppure è precedente ai trasferimenti autenticati. Chiedi al mittente un nuovo link.";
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
  if (!response.ok) throw new Error(`client Tailcat non disponibile (HTTP ${response.status})`);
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
    if (chunk === null) throw new Error("Il mittente ha chiuso la connessione prima della risposta.");
    if (data.length + chunk.length > MAX_RESPONSE_HEADER_SIZE) throw new Error("Risposta HTTP troppo grande.");
    const combined = new Uint8Array(data.length + chunk.length);
    combined.set(data);
    combined.set(chunk, data.length);
    data = combined;
    end = findHeaderEnd(data);
  }
  const lines = new TextDecoder("latin1").decode(data.subarray(0, end)).split("\r\n");
  const status = lines.shift().match(/^HTTP\/\d(?:\.\d)? (\d{3})/);
  if (!status) throw new Error("Risposta HTTP non valida.");
  const headers = {};
  for (const line of lines) {
    const colon = line.indexOf(":");
    if (colon <= 0) continue;
    const name = line.slice(0, colon).trim().toLowerCase();
    if (name === "content-length" && Object.hasOwn(headers, name)) {
      throw new Error("Intestazione Content-Length duplicata.");
    }
    headers[name] = line.slice(colon + 1).trim();
  }
  return { status: Number(status[1]), headers, body: data.subarray(end + 4) };
}

function requireStatus(response, expected) {
  if (response.status !== expected) throw new Error(`Il mittente ha risposto HTTP ${response.status}.`);
}

function parseContentLength(headers) {
  const text = headers["content-length"];
  if (!text || !/^\d+$/.test(text) || text.length > 13) {
    throw new Error("Il mittente non ha dichiarato una dimensione file valida.");
  }
  const length = Number(text);
  if (!Number.isSafeInteger(length) || length > MAX_FILE_SIZE) {
    throw new Error("Il file supera il limite di 2 TB.");
  }
  return length;
}

async function sendControl(conn, path, token) {
  const request = new TextEncoder().encode(
    `POST ${path} HTTP/1.1\r\nHost: tailtransfert\r\nAuthorization: Bearer ${token}\r\nContent-Length: 0\r\n\r\n`,
  );
  await conn.write(request);
  const response = await readResponseHead(conn);
  if (response.body.length !== 0) throw new Error("Corpo della risposta inatteso.");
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
    setStatus("Il salvataggio diretto su disco richiede Chrome, Edge o Chromium per desktop.");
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
    setStatus(`Download non riuscito: ${error.message}`);
    return;
  }

  let fileHandle;
  try {
    fileHandle = await savePicker;
  } catch (error) {
    resetButton();
    if (error.name === "AbortError") setStatus("Pronto per scaricare il file.");
    else setStatus(`Download non riuscito: ${error.message}`);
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
    setStatus("Connessione al mittente…");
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
    setStatus(`Ricezione di ${formatBytes(total)}…`);

    const writeChunk = async (chunk) => {
      if (chunk.length === 0) return;
      if (bodyRead + chunk.length > total) throw new Error("Il file ricevuto supera la dimensione dichiarata.");
      bodyRead += chunk.length;
      await writer.write(chunk);
      saved += chunk.length;
      const percent = total === 0 ? 0 : Math.min(99, Math.floor((100 * saved) / total));
      progressElement.value = percent;
      setStatus(`Salvati ${formatBytes(saved)} di ${formatBytes(total)} (${percent}%)`);
    };

    await writeChunk(head.body);
    while (bodyRead < total) {
      const chunk = await conn.read();
      if (chunk === null) throw new Error("Il mittente ha chiuso la connessione prima di inviare tutto il file.");
      await writeChunk(chunk);
    }
    if (saved !== total) throw new Error("È stata salvata solo una parte del file.");

    await writer.close();
    fileClosed = true;
    fileSaved = true;
    progressElement.value = 100;
    setStatus("File salvato. Conferma al mittente…");

    await sendControl(conn, "/complete", share.token);
    confirmed = true;
    await conn.closeWrite();
    while ((await conn.read()) !== null) {}
    setStatus(`Salvato: ${share.name} (${formatBytes(total)}).`);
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
      if (confirmed) setStatus(`Salvato: ${share.name} (${formatBytes(total)}).`);
      else setStatus(`File salvato, ma il mittente non è stato avvisato: ${error.message}`);
    } else {
      progressElement.hidden = true;
      setStatus(`Download non riuscito: ${error.message}`);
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
    setStatus("Il salvataggio diretto su disco richiede Chrome, Edge o Chromium per desktop.");
    return;
  }
  const expectedHash = location.hash;
  downloadButton.disabled = true;
  setStatus("Carico il client Tailcat…");
  try {
    await ensureTailcat();
    if (location.hash !== expectedHash || downloading) return;
    downloadButton.disabled = false;
    setStatus(`Pronto per salvare ${share.name}.`);
  } catch (error) {
    setStatus(`Impossibile preparare il download: ${error.message}`);
  }
}

downloadButton.addEventListener("click", downloadFile);
window.addEventListener("hashchange", preparePage);
preparePage();
