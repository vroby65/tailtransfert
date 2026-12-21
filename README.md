# Tailtransfert

Avvia `tailtransfert` e scegli un file con le frecce e Invio. La freccia a sinistra torna alla cartella precedente. Premi `c` per copiare il link, oppure selezionalo nel terminale.

Il destinatario apre il link in un browser e premi **Scarica file** nella pagina. Non deve installare Tailcat né creare un account. La pagina carica il client WebAssembly di Tailcat da GitHub Pages e salva il file con il nome originale.

Il mittente mostra i byte inviati e chiude la condivisione dopo il primo invio completato. Esc annulla. Condividi il link con il destinatario, perché contiene l’indirizzo segreto per accedere al file.

Il trasferimento usa Tailcat senza account e senza configurazioni sul modem. Quando serve il relay DERP, i byte del file viaggiano cifrati con WireGuard. [Come funziona Tailcat](https://github.com/tailscale/tailcat/blob/v0.8.0/README.md#how-it-works)

## Compilazione

```bash
go test ./...
CGO_ENABLED=0 go build -trimpath .
```

La pagina pubblica si trova in `docs/` ed è servita da GitHub Pages. Contiene il client WebAssembly ufficiale di Tailcat 0.8.0; l’indirizzo della condivisione resta nel frammento dell’URL e non viene inviato a GitHub.
