package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEncryptedDownload(t *testing.T) {
	const origin = "https://ricevitore.example"
	data := bytes.Repeat([]byte("contenuto di prova\x00\n"), chunkSize/19+1)
	file := &sharedFile{name: "Foto di città #1.txt", size: int64(len(data)), source: bytes.NewReader(data)}
	handler := file.handler("/d/test", origin)
	head := httptest.NewRecorder()
	handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/d/test", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 || file.latest.Load() != nil {
		t.Fatal("HEAD ha avviato un download")
	}
	other := httptest.NewRecorder()
	handler.ServeHTTP(other, httptest.NewRequest(http.MethodGet, "/altro.txt", nil))
	if other.Code != http.StatusNotFound {
		t.Fatalf("altro percorso: HTTP %d", other.Code)
	}
	get := func() []byte {
		got := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/d/test", nil)
		req.Header.Set("Origin", origin)
		handler.ServeHTTP(got, req)
		if got.Code != http.StatusOK || got.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("risposta inattesa: HTTP %d, %v", got.Code, got.Header())
		}
		return got.Body.Bytes()
	}
	wire := get()
	if bytes.Contains(wire, data[:128]) || bytes.Contains(wire, []byte(file.name)) || bytes.Equal(wire, get()) {
		t.Fatal("file o nome in chiaro, oppure cifratura identica fra richieste")
	}
	cipher, err := responseCipher(file.key, wire[4:36])
	if err != nil {
		t.Fatal(err)
	}
	headerEnd := 40 + int(binary.BigEndian.Uint32(wire[36:40]))
	header, err := cipher.Open(nil, recordNonce(0), wire[40:headerEnd], nil)
	if err != nil {
		t.Fatal(err)
	}
	var metadata fileHeader
	if err := json.Unmarshal(header, &metadata); err != nil || metadata.Name != file.name || metadata.Size != file.size {
		t.Fatalf("metadati inattesi: %+v, %v", metadata, err)
	}
	remaining := wire[headerEnd:]
	for index, offset := uint64(1), 0; offset < len(data); index++ {
		size := min(chunkSize, len(data)-offset)
		length := size + cipher.Overhead()
		plain, err := cipher.Open(nil, recordNonce(index), remaining[:length], nil)
		if err != nil || !bytes.Equal(plain, data[offset:offset+size]) {
			t.Fatalf("blocco %d diverso dall'originale: %v", index, err)
		}
		remaining[0] ^= 1
		if _, err := cipher.Open(nil, recordNonce(index), remaining[:length], nil); err == nil {
			t.Fatal("blocco alterato accettato")
		}
		remaining, offset = remaining[length:], offset+size
	}
	progress := file.latest.Load()
	if len(remaining) != 0 || progress.sent.Load() != file.size || progress.state.Load() != sent {
		t.Fatal("dimensione o progresso finale inatteso")
	}
}

type pausedReader struct {
	data    *bytes.Reader
	paused  chan struct{}
	release chan struct{}
}

func (r pausedReader) ReadAt(buf []byte, offset int64) (int, error) {
	if offset == chunkSize {
		close(r.paused)
		<-r.release
	}
	return r.data.ReadAt(buf, offset)
}

func TestProgressDuringDownload(t *testing.T) {
	data := make([]byte, 2*chunkSize)
	source := pausedReader{bytes.NewReader(data), make(chan struct{}), make(chan struct{})}
	file := &sharedFile{name: "prova.bin", size: int64(len(data)), source: source}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		file.handler("/d/test", "").ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/d/test", nil))
	}()
	select {
	case <-source.paused:
	case <-time.After(time.Second):
		close(source.release)
		t.Fatal("il download non ha raggiunto il punto di prova")
	}
	progress := file.latest.Load()
	partial, state := progress.sent.Load(), progress.state.Load()
	close(source.release)
	<-finished
	if partial != chunkSize || state != sending || progress.state.Load() != sent {
		t.Fatalf("progresso intermedio errato: %d byte, stato %d", partial, state)
	}
}
