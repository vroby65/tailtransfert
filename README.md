# Tailtransfert

Apri l’eseguibile della tua piattaforma e scegli il file nel pannello del browser. Da terminale puoi passare il percorso direttamente.

[Scarica la release per Linux, Windows o macOS](https://github.com/vroby65/tailtransfert/releases/latest).

```bash
tailtransfert "nome del file.pdf"
```

L’eseguibile include il connettore Cloudflare Quick Tunnel. La connessione parte in uscita e funziona senza account Cloudflare e senza configurazioni sul modem. [Cloudflare Quick Tunnels](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/)

Premi **Copia indirizzo** e manda il link al destinatario. Chi lo riceve apre la pagina su GitHub Pages e preme **Scarica file**. Il browser decifra i byte in locale. Il pannello mostra i byte inviati durante il download più recente. **Termina condivisione** chiude il link.

Tailtransfert cifra nome e contenuto del file sul PC con AES-256-GCM. Il tunnel trasporta i byte cifrati. La chiave viaggia nel frammento del link e chiunque possieda il link completo può usarla. La pagina di ricezione è ospitata separatamente su GitHub Pages e va considerata fidata. [Frammento URL](https://developer.mozilla.org/en-US/docs/Web/URI/Reference/Fragment)

## Compilazione

Con Go 1.27.5 o successivo, esegui `go test ./...` e `CGO_ENABLED=0 go build -trimpath .`. Per una compilazione incrociata imposta `GOOS` e `GOARCH`. Su Windows usa l’estensione `.exe` per il risultato.
