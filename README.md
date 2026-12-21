# Tailtransfert

Run `tailtransfert` to open the file picker. After you select a file, the window shows the link; **Copy link** copies it to the clipboard with one click, and **Close** ends the share. The link also remains selectable in the window.

Linux requires Zenity and a compatible clipboard manager (`xclip`, `xsel`, or `wl-clipboard`). On Windows and macOS, the application uses native dialogs and the system clipboard.

The recipient opens the link in desktop Chrome, Edge, or Chromium and selects **Choose and save file**. They do not need to install Tailcat or create an account. The page loads Tailcat’s WebAssembly client from GitHub Pages and writes the incoming data directly to the selected file on disk; it does not buffer the file in browser memory. Files up to 2 TB (2,000,000,000,000 bytes) are supported.

The recipient app confirms delivery to the sender only after the file has been closed successfully. Links created by earlier versions, which do not contain the confirmation token, are not supported; create a new link.

The sender ends the share and closes the window after the first completed transfer. Share the link with the recipient because it contains the secret address for accessing the file.

Tailcat transfers files without accounts or router configuration. When the DERP relay is needed, the file bytes travel encrypted with WireGuard. [How Tailcat works](https://github.com/tailscale/tailcat/blob/v0.8.0/README.md#how-it-works)

## Downloads

Prebuilt binaries for Linux, Windows, and macOS (`amd64` and `arm64`) are available from [GitHub Releases](https://github.com/vroby65/tailtransfert/releases).

## Build

```bash
GOTOOLCHAIN=auto go test ./...
GOTOOLCHAIN=auto CGO_ENABLED=0 go build -trimpath .
```

The public page lives in `docs/` and is served by GitHub Pages. It contains the official Tailcat 0.8.0 WebAssembly client; the share address remains in the URL fragment and is not sent to GitHub.
