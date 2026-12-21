const statusElement = document.getElementById("status");
const downloadButton = document.getElementById("download");
const progressElement = document.getElementById("progress");
let wasmPromise;
let downloading = false;

function setStatus(text) {
  statusElement.textContent = text;
}

function shareAddress() {
  let address = location.hash.slice(1);
  try {
    address = decodeURIComponent(address);
  } catch {}
  return address.trim();
}

function formatBytes(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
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
    if (data.length + chunk.length > 64 * 1024) throw new Error("Risposta HTTP troppo grande.");
    const combined = new Uint8Array(data.length + chunk.length);
    combined.set(data);
    combined.set(chunk, data.length);
    data = combined;
    end = findHeaderEnd(data);
  }
  const lines = new TextDecoder().decode(data.subarray(0, end)).split("\r\n");
  const status = lines.shift().match(/^HTTP\/\d(?:\.\d)? (\d{3})/);
  if (!status) throw new Error("Risposta HTTP non valida.");
  if (Number(status[1]) !== 200) throw new Error(`Il mittente ha risposto HTTP ${status[1]}.`);
  const headers = {};
  for (const line of lines) {
    const colon = line.indexOf(":");
    if (colon > 0) headers[line.slice(0, colon).trim().toLowerCase()] = line.slice(colon + 1).trim();
  }
  return { headers, body: data.subarray(end + 4) };
}

function responseFilename(disposition) {
  if (disposition) {
    const extended = disposition.match(/filename\*\s*=\s*([^']*)'[^']*'([^;]+)/i);
    if (extended) {
      try {
        return decodeURIComponent(extended[2].trim());
      } catch {}
    }
    const quoted = disposition.match(/filename\s*=\s*"((?:\\.|[^"])*)"/i);
    if (quoted) return quoted[1].replace(/\\(.)/g, "$1");
    const plain = disposition.match(/filename\s*=\s*([^;]+)/i);
    if (plain) return plain[1].trim();
  }
  return "tailtransfert-download";
}

function startBrowserDownload(chunks, filename) {
  const url = URL.createObjectURL(new Blob(chunks));
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

async function downloadFile() {
  const address = shareAddress();
  if (!address || downloading) return;
  downloading = true;
  downloadButton.disabled = true;
  progressElement.hidden = false;
  progressElement.removeAttribute("value");
  let conn;
  try {
    setStatus("Connessione al mittente…");
    conn = await tailcatDial({
      addr: address,
      derpMapURL: "https://tailcat.dev/derpmap.json",
      port: 80,
    });
    const request = new TextEncoder().encode("GET / HTTP/1.1\r\nHost: tailtransfert\r\nConnection: close\r\n\r\n");
    await conn.write(request);
    const head = await readResponseHead(conn);
    const lengthText = head.headers["content-length"];
    const total = lengthText && /^\d+$/.test(lengthText) ? Number(lengthText) : null;
    const filename = responseFilename(head.headers["content-disposition"]);
    const chunks = [];
    let received = 0;

    const add = (chunk) => {
      if (!chunk.length) return;
      chunks.push(chunk);
      received += chunk.length;
      if (total === null) {
        setStatus(`Ricevuti ${formatBytes(received)}…`);
      } else {
        const percent = Math.min(100, Math.floor((100 * received) / total));
        progressElement.value = percent;
        setStatus(`Ricevuti ${formatBytes(received)} di ${formatBytes(total)} (${percent}%)`);
      }
    };

    add(head.body);
    while (total === null || received < total) {
      const chunk = await conn.read();
      if (chunk === null) break;
      add(chunk);
      if (total !== null && received > total) throw new Error("Il file ricevuto supera la dimensione dichiarata.");
    }
    if (total !== null && received !== total) throw new Error("Download incompleto.");
    if (total === null) progressElement.removeAttribute("value");
    else progressElement.value = 100;
    startBrowserDownload(chunks, filename);
    setStatus(`Download pronto: ${filename} (${formatBytes(received)}).`);
  } catch (error) {
    progressElement.hidden = true;
    setStatus(`Download non riuscito: ${error.message}`);
    downloadButton.disabled = false;
  } finally {
    if (conn) conn.close();
    downloading = false;
  }
}

async function preparePage() {
  if (downloading) return;
  if (!shareAddress()) {
    downloadButton.disabled = true;
    setStatus("Link incompleto: manca l’indirizzo della condivisione.");
    return;
  }
  downloadButton.disabled = true;
  setStatus("Carico il client Tailcat…");
  try {
    await ensureTailcat();
    if (!shareAddress()) return;
    downloadButton.disabled = false;
    setStatus("Pronto per scaricare il file.");
  } catch (error) {
    setStatus(`Impossibile preparare il download: ${error.message}`);
  }
}

downloadButton.addEventListener("click", downloadFile);
window.addEventListener("hashchange", preparePage);
preparePage();
