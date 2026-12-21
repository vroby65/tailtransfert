'use strict';

const status = document.getElementById('status');
const button = document.getElementById('download');
const progress = document.getElementById('progress');
const parameters = new URLSearchParams(location.hash.slice(1));
const ciphertext = parameters.get('file');
const key = parameters.get('chiave');

async function prepare() {
  if (!ciphertext || !/^[A-Za-z0-9_-]{43}$/.test(key ?? '')) {
    status.textContent = 'Apri il link completo ricevuto da Tailtransfert.';
    return;
  }
  if (!navigator.serviceWorker || !crypto.subtle) {
    status.textContent = 'Apri il link in un browser aggiornato con i download cifrati abilitati.';
    return;
  }
  const registration = await navigator.serviceWorker.register('./sw.js');
  await navigator.serviceWorker.ready;
  if (!navigator.serviceWorker.controller) {
    await new Promise(resolve => {
      navigator.serviceWorker.addEventListener('controllerchange', resolve, {once: true});
    });
  }
  status.textContent = 'Il file verrà decifrato nel tuo browser.';
  button.hidden = false;
  button.addEventListener('click', () => {
    button.disabled = true;
    status.textContent = 'Apro il download…';
    progress.value = 0;
    progress.hidden = false;
    const channel = new MessageChannel();
    const id = crypto.randomUUID();
    channel.port1.onmessage = ({ data }) => {
      switch (data.type) {
        case 'ready':
          location.assign(new URL('download/' + id, registration.scope));
          break;
        case 'progress':
          status.textContent = 'Decifro «' + data.name + '»…';
          progress.value = data.percent;
          break;
        case 'finished':
          status.textContent = 'File inviato ai download del browser.';
          progress.value = 100;
          channel.port1.close();
          break;
        case 'error':
          status.textContent = data.message;
          channel.port1.close();
          button.disabled = false;
          break;
      }
    };
    navigator.serviceWorker.controller.postMessage({id, ciphertext, key}, [channel.port2]);
  });
}

prepare().catch(() => {
  status.textContent = 'Impossibile preparare il download in questo browser.';
});
