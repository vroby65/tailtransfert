package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"tailscale.com/tstest/integration"
)

func TestRecipientURLContainsFileAndToken(t *testing.T) {
	address := tailcat.Addr("tcprova")
	name := "Foto di città #1.bin"
	token := "segreto"
	got := recipientURL(address, name, token)
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != "vroby65.github.io" || parsed.Path != "/tailtransfert/" {
		t.Fatalf("link del destinatario inatteso: %q", got)
	}
	fragment, err := url.ParseQuery(strings.TrimPrefix(parsed.Fragment, string(address)+"?"))
	if err != nil {
		t.Fatal(err)
	}
	if fragment.Get("name") != name || fragment.Get("token") != token {
		t.Fatalf("dati nel frammento: %q", parsed.Fragment)
	}
	if !strings.HasPrefix(parsed.Fragment, string(address)+"?") {
		t.Fatalf("indirizzo assente dal link: %q", got)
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
		t.Fatal("un GET senza conferma ha chiuso la condivisione")
	default:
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

func TestCompleteRequiresToken(t *testing.T) {
	s := newShare("prova.bin", bytes.NewReader([]byte("contenuto")), 9)
	server := httptest.NewServer(s.handler())
	defer server.Close()

	getShare(t, server.URL)
	for _, authorization := range []string{"", "Bearer errato"} {
		headers := map[string]string{}
		if authorization != "" {
			headers["Authorization"] = authorization
		}
		response := postWithHeaders(t, server.URL+"/complete", headers)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q: HTTP %d", authorization, response.StatusCode)
		}
		response.Body.Close()
		select {
		case <-s.delivered:
			t.Fatal("una conferma non autorizzata ha chiuso la condivisione")
		default:
		}
	}
}

func TestCompleteWaitsForClientToClose(t *testing.T) {
	s := newShare("prova.bin", bytes.NewReader([]byte("contenuto")), 9)
	server := httptest.NewServer(s.handler())
	defer server.Close()

	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: tailtransfert\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := io.ReadAll(response.Body); err != nil || string(body) != "contenuto" {
		t.Fatalf("GET: %q, %v", body, err)
	}
	response.Body.Close()

	request := fmt.Sprintf("POST /complete HTTP/1.1\r\nHost: tailtransfert\r\nAuthorization: Bearer %s\r\nContent-Length: 0\r\n\r\n", s.token)
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	response, err = http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("conferma: HTTP %d", response.StatusCode)
	}
	response.Body.Close()
	select {
	case <-s.delivered:
		t.Fatal("la condivisione si è chiusa prima della chiusura del client")
	default:
	}
	conn.Close()
	select {
	case <-s.delivered:
	case <-time.After(5 * time.Second):
		t.Fatal("la condivisione non si è chiusa dopo la chiusura del client")
	}
}

func TestFailedDownloadCanBeRetried(t *testing.T) {
	s := newShare("prova.bin", bytes.NewReader([]byte("contenuto")), 9)
	server := httptest.NewServer(s.handler())
	defer server.Close()

	getShare(t, server.URL)
	response := postWithHeaders(t, server.URL+"/failed", map[string]string{"Authorization": "Bearer " + s.token})
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("annullamento: HTTP %d", response.StatusCode)
	}
	response.Body.Close()
	getShare(t, server.URL)
}

func TestFailedTransferInProgressCanBeRetried(t *testing.T) {
	data := []byte("contenuto")
	reader := &blockingReaderAt{data: data, started: make(chan struct{}), release: make(chan struct{})}
	s := newShare("prova.bin", reader, int64(len(data)))
	handler := s.handler()
	firstDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		close(firstDone)
	}()
	<-reader.started

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/failed", nil)
	request.Header.Set("Authorization", "Bearer "+s.token)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("annullamento: HTTP %d", response.Code)
	}
	close(reader.release)
	<-firstDone
	if s.sending.Load() || s.transferDone.Load() {
		t.Fatal("il vecchio invio ha riattivato la condivisione annullata")
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), data) {
		t.Fatalf("nuovo invio: HTTP %d, %q", response.Code, response.Body.Bytes())
	}
}

type blockingReaderAt struct {
	data    []byte
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.release
	if offset >= int64(len(r.data)) {
		return 0, io.EOF
	}
	return copy(p, r.data[offset:]), nil
}

func TestFileSizeLimit(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "tailtransfert-size-*")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, test := range []struct {
		size    int64
		wantErr bool
	}{
		{size: maxFileSize, wantErr: false},
		{size: maxFileSize + 1, wantErr: true},
	} {
		if err := file.Truncate(test.size); err != nil {
			t.Fatal(err)
		}
		info, err := file.Stat()
		if err != nil {
			t.Fatal(err)
		}
		err = checkFile(info)
		if (err != nil) != test.wantErr {
			t.Fatalf("dimensione %d: errore %v, atteso errore=%v", test.size, err, test.wantErr)
		}
	}
	if maxFileSize != 2_000_000_000_000 {
		t.Fatalf("limite: %d", maxFileSize)
	}
}

func TestSentPercent(t *testing.T) {
	for _, test := range []struct {
		sent int64
		size int64
		want int
	}{
		{sent: 0, size: 10, want: 0},
		{sent: 5, size: 10, want: 50},
		{sent: 9, size: 10, want: 90},
		{sent: 10, size: 10, want: 100},
		{sent: 11, size: 10, want: 100},
		{sent: 0, size: 0, want: 100},
	} {
		if got := sentPercent(test.sent, test.size); got != test.want {
			t.Fatalf("sentPercent(%d, %d) = %d, atteso %d", test.sent, test.size, got, test.want)
		}
	}
}

func TestLargeTransferOverTailcat(t *testing.T) {
	data := make([]byte, 8<<20)
	for i := range data {
		data[i] = byte(i*31 + i>>8)
	}
	path := t.TempDir() + "/grande.bin"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(data)

	dm := integration.RunDERPAndSTUN(t, t.Logf, "127.0.0.1")
	tunnel := &tailcat.Server{Region: dm.Regions[1], Logf: t.Logf}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	transfer, err := startTransferWithTailcat(ctx, path, tunnel)
	if err != nil {
		t.Fatal(err)
	}
	client := &tailcat.Client{Server: tunnel.TailcatAddr(), Logf: t.Logf}
	defer client.Close()
	conn, err := client.DialTCPPort(ctx, 80)
	if err != nil {
		t.Fatal(err)
	}

	reader := bufio.NewReader(conn)
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: tailtransfert\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.ContentLength != int64(len(data)) {
		t.Fatalf("Content-Length: %d", response.ContentLength)
	}
	hasher := sha256.New()
	buffer := make([]byte, 32<<10)
	for {
		n, readErr := response.Body.Read(buffer)
		if n > 0 {
			hasher.Write(buffer[:n])
			time.Sleep(time.Millisecond)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
	}
	response.Body.Close()
	if !bytes.Equal(hasher.Sum(nil), wantHash[:]) {
		t.Fatal("SHA-256 diverso durante il trasferimento Tailcat")
	}

	request := fmt.Sprintf("POST /complete HTTP/1.1\r\nHost: tailtransfert\r\nAuthorization: Bearer %s\r\nContent-Length: 0\r\n\r\n", transfer.token)
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	response, err = http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("conferma: HTTP %d", response.StatusCode)
	}
	response.Body.Close()
	select {
	case <-transfer.delivered:
		t.Fatal("il mittente non ha atteso la chiusura del client")
	default:
	}
	closeWriter, ok := conn.(interface{ CloseWrite() error })
	if !ok {
		t.Fatalf("la connessione %T non supporta CloseWrite", conn)
	}
	if err := closeWriter.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if n, err := reader.Read(buffer); n != 0 || err != io.EOF {
		t.Fatalf("chiusura del mittente: %d byte, %v", n, err)
	}
	conn.Close()
	select {
	case <-transfer.done:
	case <-time.After(10 * time.Second):
		t.Fatal("il mittente non ha ricevuto la chiusura del client")
	}
	client.Close()
	if !transfer.finished.Load() {
		t.Fatal("il trasferimento non risulta confermato")
	}
}

func getShare(t *testing.T, baseURL string) {
	t.Helper()
	response, err := http.Get(baseURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET: HTTP %d", response.StatusCode)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Fatal(err)
	}
}

func postWithHeaders(t *testing.T, target string, headers map[string]string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}
