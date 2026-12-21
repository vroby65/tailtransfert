# Tailtransfert

Avvia `tailtransfert`: si apre il selettore di file. Dopo la scelta, la finestra mostra il link; **Copia link** lo mette negli appunti con un click e **Chiudi** interrompe la condivisione. Il link resta anche selezionabile nella finestra.

Su Linux servono Zenity e un gestore degli appunti compatibile (`xclip`, `xsel` o `wl-clipboard`). Su Windows e macOS l’applicazione usa i dialoghi nativi e gli appunti di sistema.

Il destinatario apre il link in Chrome, Edge o Chromium per desktop e preme **Scegli e salva file**. Non deve installare Tailcat né creare un account. La pagina carica il client WebAssembly di Tailcat da GitHub Pages e scrive direttamente i dati ricevuti nel file scelto sul disco; non accumula il file nella memoria del browser. Sono supportati file fino a 2 TB (2.000.000.000.000 byte).

L’app del destinatario conferma la consegna al mittente solo dopo la chiusura corretta del file. I link creati dalle versioni precedenti, privi del token di conferma, non sono supportati: crea un nuovo link.

Il mittente chiude la condivisione e la relativa finestra dopo il primo invio completato. Condividi il link con il destinatario, perché contiene l’indirizzo segreto per accedere al file.

Il trasferimento usa Tailcat senza account e senza configurazioni sul modem. Quando serve il relay DERP, i byte del file viaggiano cifrati con WireGuard. [Come funziona Tailcat](https://github.com/tailscale/tailcat/blob/v0.8.0/README.md#how-it-works)

## Download

I binari precompilati per Linux, Windows e macOS (`amd64` e `arm64`) sono disponibili nelle [release GitHub](https://github.com/vroby65/tailtransfert/releases).

## Compilazione

```bash
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto CGO_ENABLED=0 go build -trimpath .
```

La pagina pubblica si trova in `docs/` ed è servita da GitHub Pages. Contiene il client WebAssembly ufficiale di Tailcat 0.8.0; l’indirizzo della condivisione resta nel frammento dell’URL e non viene inviato a GitHub.
