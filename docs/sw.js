'use strict';

const chunkSize = 1024 * 1024;
const tagSize = 16;
const wireType = 'application/vnd.tailtransfert.encrypted';
const pending = new Map();
const scope = new URL(self.registration.scope);

self.addEventListener('install', event => event.waitUntil(self.skipWaiting()));
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));

self.addEventListener('message', event => {
  const {id, ciphertext, key} = event.data ?? {};
  const port = event.ports[0];
  if (!port) return;
  let url;
  try { url = new URL(ciphertext); } catch {}
  if (typeof id !== 'string' || !/^[a-f0-9-]{36}$/.test(id) || typeof key !== 'string' || !/^[A-Za-z0-9_-]{43}$/.test(key) ||
      !url || url.protocol !== 'https:' || !/^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.){2,}ts\.net$/.test(url.hostname) ||
      url.username || url.password || url.port || url.search || url.hash || !/^\/d\/[A-Z2-7]{26}$/.test(url.pathname)) {
    port.postMessage({type: 'error', message: 'Link Tailtransfert non valido.'});
    port.close();
    return;
  }
  pending.set(id, {url: url.href, key, port});
  setTimeout(() => pending.delete(id), 10000);
  port.postMessage({type: 'ready'});
});

self.addEventListener('fetch', event => {
  const address = new URL(event.request.url);
  const prefix = scope.pathname + 'download/';
  if (address.origin !== scope.origin || !address.pathname.startsWith(prefix)) return;
  const id = address.pathname.slice(prefix.length);
  const job = pending.get(id);
  if (!job) {
    event.respondWith(new Response('Riapri il link Tailtransfert.', {status: 404}));
    return;
  }
  pending.delete(id);
  let finish;
  event.waitUntil(new Promise(resolve => { finish = resolve; }));
  event.respondWith(download(job, finish));
});

async function download({url, key, port}, finish) {
  let reader;
  const stop = (type, message) => {
    port.postMessage({type, message});
    port.close();
    finish();
  };
  try {
    const response = await fetch(url, {credentials: 'omit', redirect: 'error', cache: 'no-store', referrerPolicy: 'no-referrer'});
    if (!response.ok || response.headers.get('Content-Type') !== wireType || !response.body) {
      throw new Error('Il mittente ha chiuso la condivisione o il link è scaduto.');
    }
    reader = response.body.getReader();
    let spare = new Uint8Array(0);
    async function readExactly(length) {
      const buffer = new Uint8Array(length);
      let offset = 0;
      while (offset < length) {
        if (!spare.length) {
          const next = await reader.read();
          if (next.done) throw new Error('Download incompleto.');
          spare = next.value;
        }
        const take = Math.min(length - offset, spare.length);
        buffer.set(spare.subarray(0, take), offset);
        spare = spare.subarray(take);
        offset += take;
      }
      return buffer;
    }

    const prefix = await readExactly(40);
    if (new TextDecoder().decode(prefix.subarray(0, 4)) !== 'TTF1') throw new Error('Formato cifrato sconosciuto.');
    const headerLength = new DataView(prefix.buffer).getUint32(36);
    if (headerLength < tagSize || headerLength > 4096) throw new Error('Metadati cifrati non validi.');
    const bytes = Uint8Array.from(atob(key.replace(/-/g, '+').replace(/_/g, '/')), character => character.charCodeAt(0));
    const masterKey = await crypto.subtle.importKey('raw', bytes, 'HKDF', false, ['deriveKey']);
    const responseKey = await crypto.subtle.deriveKey({name: 'HKDF', hash: 'SHA-256', salt: prefix.subarray(4, 36), info: new TextEncoder().encode('Tailtransfert v1')}, masterKey, {name: 'AES-GCM', length: 256}, false, ['decrypt']);
    async function record(index, length) {
      const iv = new Uint8Array(12);
      new DataView(iv.buffer).setBigUint64(4, BigInt(index));
      const ciphertext = await readExactly(length);
      try {
        return await crypto.subtle.decrypt({name: 'AES-GCM', iv}, responseKey, ciphertext);
      } catch {
        throw new Error('Chiave errata o dati alterati.');
      }
    }
    const {name, size} = JSON.parse(new TextDecoder().decode(await record(0, headerLength)));
    if (typeof name !== 'string' || !name || !Number.isSafeInteger(size) || size < 0) {
      throw new Error('Metadati del file non validi.');
    }
    const filename = name.replace(/[\\/\x00-\x1f\x7f]/g, '_');
    const escaped = encodeURIComponent(filename).replace(/['()*]/g, c => '%' + c.charCodeAt(0).toString(16));
    let remaining = size;
    let index = 1;
    const stream = new ReadableStream({
      async pull(controller) {
        try {
          let plaintext;
          if (remaining > 0) {
            const length = Math.min(chunkSize, remaining);
            plaintext = new Uint8Array(await record(index++, length + tagSize));
            remaining -= length;
          }
          if (remaining === 0 && (spare.length || !(await reader.read()).done)) throw new Error('Il file contiene dati inattesi.');
          if (plaintext) controller.enqueue(plaintext);
          if (remaining === 0) {
            controller.close();
            stop('finished');
          } else {
            port.postMessage({type: 'progress', name: filename, percent: Math.floor((size - remaining) / size * 100)});
          }
        } catch (error) {
          controller.error(error);
          reader.cancel().catch(() => {});
          stop('error', error.message);
        }
      },
      async cancel() {
        try { await reader.cancel(); } finally { stop('error', 'Download annullato.'); }
      }
    });
    return new Response(stream, {headers: {
      'Content-Type': 'application/octet-stream',
      'Content-Disposition': "attachment; filename*=UTF-8''" + escaped,
      'Content-Length': String(size),
      'X-Content-Type-Options': 'nosniff',
      'Cache-Control': 'no-store'
    }});
  } catch (error) {
    if (reader) reader.cancel().catch(() => {});
    const message = error instanceof TypeError ? 'Il mittente o il tunnel non è raggiungibile.' : error.message;
    stop('error', message);
    return new Response(message, {status: 502, headers: {'Content-Type': 'text/plain; charset=utf-8'}});
  }
}
