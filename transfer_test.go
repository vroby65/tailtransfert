package main

import (
	"bytes"
	"mime"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tailscale/tailcat"
)

func TestRecipientURLOpensBrowserDownload(t *testing.T) {
	address := tailcat.Addr("tcprova")
	if got, want := recipientURL(address), "https://vroby65.github.io/tailtransfert/#tcprova"; got != want {
		t.Fatalf("link del destinatario: %q, atteso %q", got, want)
	}
}

func TestShareServesOnlyOneFile(t *testing.T) {
	data := []byte("contenuto di prova\x00\n")
	s := newShare("Foto di città #1.bin", bytes.NewReader(data), int64(len(data)))
	handler := s.handler()
	request := func(method, path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
		return response
	}
	if response := request(http.MethodGet, "/altro.txt"); response.Code != http.StatusNotFound {
		t.Fatalf("altro percorso: HTTP %d", response.Code)
	}
	if response := request(http.MethodHead, "/"); response.Code != http.StatusOK || response.Body.Len() != 0 || s.sending.Load() {
		t.Fatal("HEAD ha consumato la condivisione")
	}
	response := request(http.MethodGet, "/")
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), data) {
		t.Fatal("contenuto ricevuto diverso dal file selezionato")
	}
	media, params, err := mime.ParseMediaType(response.Header().Get("Content-Disposition"))
	if err != nil || media != "attachment" || params["filename"] != s.name {
		t.Fatalf("nome del download non conservato: %v", response.Header())
	}
	if s.sent.Load() != s.size {
		t.Fatal("progresso finale inesatto")
	}
	select {
	case <-s.delivered:
	default:
		t.Fatal("manca la conferma di completamento")
	}
	if response := request(http.MethodGet, "/"); response.Code != http.StatusConflict {
		t.Fatalf("secondo download: HTTP %d", response.Code)
	}
}

func TestIncompleteDownloadDoesNotEndShare(t *testing.T) {
	s := newShare("prova.bin", bytes.NewReader([]byte("corto")), 10)
	s.handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	select {
	case <-s.delivered:
		t.Fatal("invio incompleto segnalato come concluso")
	default:
	}
	if s.sending.Load() {
		t.Fatal("l'invio incompleto impedisce una riprova")
	}
}
