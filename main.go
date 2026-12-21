package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed panel.html
var panelHTML []byte

type panelState struct {
	Phase string `json:"phase"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Error string `json:"error"`
	Size  int64  `json:"size"`
	Sent  int64  `json:"sent"`
}

type panel struct {
	ctx    context.Context
	stop   context.CancelFunc
	origin string
	mu     sync.Mutex
	work   sync.WaitGroup
	state  panelState
	file   *sharedFile
}

func (p *panel) begin(name string, size int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil || (p.state.Phase != "" && p.state.Phase != "error") {
		return false
	}
	p.state = panelState{Phase: "preparing", Name: name, Size: size}
	p.file = nil
	p.work.Add(1)
	return true
}

func (p *panel) fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.state = panelState{Phase: "error", Error: err.Error(), Name: p.state.Name}
	p.file = nil
}

func (p *panel) openWithRetry(pause time.Duration, open func() error) error {
	err := open()
	if !errors.Is(err, errQuickTunnelRateLimited) {
		return err
	}
	p.mu.Lock()
	p.state.Phase = "rateLimited"
	p.mu.Unlock()
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case <-time.After(pause):
	}
	p.mu.Lock()
	p.state.Phase = "connecting"
	p.mu.Unlock()
	return open()
}

func (p *panel) publish(source *os.File, name string, size int64, temporary bool) {
	defer p.work.Done()
	if temporary {
		defer os.Remove(source.Name())
	}
	defer source.Close()
	file := &sharedFile{name: name, size: size, source: source}
	rand.Read(file.key[:])
	p.mu.Lock()
	p.file = file
	p.state.Phase = "connecting"
	p.mu.Unlock()
	if err := p.openWithRetry(time.Minute, func() error { return p.tunnel(file) }); err != nil && p.ctx.Err() == nil {
		p.fail(err)
	}
}

func (p *panel) selectFile(w http.ResponseWriter, r *http.Request) {
	name, err := url.PathUnescape(r.Header.Get("X-File-Name"))
	if err != nil || name == "" || r.ContentLength < 0 {
		http.Error(w, "File non valido", http.StatusBadRequest)
		return
	}
	if !p.begin(name, r.ContentLength) {
		http.Error(w, "Una condivisione è già aperta", http.StatusConflict)
		return
	}
	file, err := os.CreateTemp("", "tailtransfert-file-*")
	if err == nil {
		var size int64
		size, err = io.Copy(file, r.Body)
		if err == nil && size != r.ContentLength {
			err = io.ErrUnexpectedEOF
		}
	}
	if err != nil {
		if file != nil {
			file.Close()
			os.Remove(file.Name())
		}
		p.fail(fmt.Errorf("lettura del file: %w", err))
		p.work.Done()
		http.Error(w, "Impossibile leggere il file", http.StatusBadRequest)
		return
	}
	go p.publish(file, name, r.ContentLength, true)
	w.WriteHeader(http.StatusAccepted)
}

func (p *panel) snapshot() panelState {
	p.mu.Lock()
	state, file := p.state, p.file
	p.mu.Unlock()
	if state.Phase == "ready" {
		if progress := file.latest.Load(); progress != nil {
			state.Sent = progress.sent.Load()
			switch progress.state.Load() {
			case sent:
				state.Sent = state.Size
				state.Phase = "sent"
			case interrupted:
				state.Phase = "interrupted"
			default:
				state.Phase = "sending"
			}
		}
	}
	return state
}

func (p *panel) handler(prefix string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+prefix+"{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Write(panelHTML)
	})
	mux.HandleFunc("GET "+prefix+"state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(p.snapshot())
	})
	mux.HandleFunc("POST "+prefix+"share", p.selectFile)
	mux.HandleFunc("POST "+prefix+"stop", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		http.NewResponseController(w).Flush()
		p.stop()
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if "http://"+r.Host != p.origin || (r.Method == http.MethodPost && r.Header.Get("Origin") != p.origin) {
			http.Error(w, "Accesso consentito solo dal pannello locale", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func openBrowser(address string) {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", address)
	case "darwin":
		command = exec.Command("open", address)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		command = exec.Command("xdg-open", address)
	default:
		return
	}
	if command.Start() == nil {
		go command.Wait()
	}
}

func run(args []string) error {
	if len(args) == 3 && args[0] == "--connector" {
		return runConnector(args[1], args[2])
	}
	if len(args) > 0 && args[0] == "--help" {
		fmt.Println("Uso: tailtransfert [file]\nSenza argomenti apre il selettore nel browser.")
		return nil
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) > 1 {
		return errors.New("specifica un solo file (usa le virgolette se il nome contiene spazi)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	origin := "http://" + listener.Addr().String()
	prefix := "/" + rand.Text() + "/"
	p := &panel{ctx: ctx, stop: stop, origin: origin}
	if len(args) == 1 {
		file, err := os.Open(args[0])
		if err != nil {
			return err
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return errors.New("indica un file leggibile")
		}
		name := filepath.Base(args[0])
		if !p.begin(name, info.Size()) {
			file.Close()
			return ctx.Err()
		}
		go p.publish(file, name, info.Size(), false)
	}
	server := &http.Server{Handler: p.handler(prefix), ReadHeaderTimeout: 5 * time.Second}
	address := origin + prefix
	fmt.Println(address)
	openBrowser(address)
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
	case err = <-result:
		stop()
	}
	server.Close()
	// Attende i trasferimenti già registrati prima di uscire.
	p.mu.Lock()
	p.mu.Unlock()
	p.work.Wait()
	return err
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tailtransfert:", strings.TrimSpace(err.Error()))
		os.Exit(1)
	}
}
