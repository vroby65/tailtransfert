# Tailtransfert

Apri l’eseguibile della tua piattaforma e scegli il file nel pannello del browser. Da terminale puoi passare il percorso direttamente.

[Scarica la release per Linux, Windows o macOS](https://github.com/vroby65/tailtransfert/releases/latest).

```bash
tailtransfert "nome del file.pdf"
```

L’eseguibile usa Tailscale Funnel. Il Funnel viene aperto e chiuso automaticamente da Tailtransfert: serve solo Tailscale installato e connesso sul PC mittente. Il destinatario non deve installare Tailscale e non serve aprire porte sul modem. [Tailscale Funnel](https://tailscale.com/kb/1223/funnel)

La prima volta Tailscale può richiedere nel browser di abilitare MagicDNS, HTTPS e Funnel per il tailnet. Tailtransfert apre automaticamente la pagina di autorizzazione e mostra anche il collegamento nel pannello. Dopo l’autorizzazione, Tailscale crea anche il certificato HTTPS. Il nome `ts.net` del PC resta stabile; Tailtransfert aggiunge un percorso casuale diverso a ogni condivisione e lo revoca alla chiusura.

Premi **Copia indirizzo** e manda il link al destinatario. Chi lo riceve apre la pagina su GitHub Pages e preme **Scarica file**. Il browser decifra i byte in locale. Il pannello mostra i byte inviati durante il download più recente. **Termina condivisione** chiude il link.

Tailtransfert cifra nome e contenuto del file sul PC con AES-256-GCM. Il tunnel trasporta i byte cifrati. La chiave viaggia nel frammento del link e chiunque possieda il link completo può usarla. La pagina di ricezione è ospitata separatamente su GitHub Pages e va considerata fidata. [Frammento URL](https://developer.mozilla.org/en-US/docs/Web/URI/Reference/Fragment)

## Compilazione

Con Go 1.26.2 o successivo, esegui `go test ./...` e `CGO_ENABLED=0 go build -trimpath .`. Per una compilazione incrociata imposta `GOOS` e `GOARCH`. Su Windows usa l’estensione `.exe` per il risultato.
