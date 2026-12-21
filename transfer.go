package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tailscale/tailcat"
)

const maxFileSize int64 = 2_000_000_000_000

type share struct {
	name         string
	file         io.ReaderAt
	size         int64
	token        string
	stateMu      sync.Mutex
	attempt      atomic.Uint64
	sending      atomic.Bool
	sent         atomic.Int64
	transferDone atomic.Bool
	finished     atomic.Bool
	finishOnce   sync.Once
	delivered    chan struct{}
}

func newShare(name string, file io.ReaderAt, size int64) *share {
	return &share{
		name:      strings.ToValidUTF8(name, "�"),
		file:      file,
		size:      size,
		token:     rand.Text(),
		delivered: make(chan struct{}),
	}
}

type progressWriter struct {
	io.Writer
	sent    *atomic.Int64
	attempt *atomic.Uint64
	id      uint64
}

func (w progressWriter) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	if w.attempt.Load() == w.id {
		w.sent.Add(int64(n))
	}
	return n, err
}

func (s *share) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(s.size, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		if s.finished.Load() {
			http.Error(w, "La condivisione è già completata.", http.StatusGone)
			return
		}
		if r.Header.Get("Authorization") != "" && !s.authorized(r) {
			http.Error(w, "Token di conferma non valido.", http.StatusUnauthorized)
			return
		}
		attempt, ok := s.beginAttempt()
		if !ok {
			http.Error(w, "La condivisione è già in corso.", http.StatusConflict)
			return
		}
		written, err := io.Copy(progressWriter{w, &s.sent, &s.attempt, attempt}, io.NewSectionReader(s.file, 0, s.size))
		s.finishAttempt(attempt, err == nil && written == s.size)
	})
	mux.HandleFunc("POST /complete", func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			http.Error(w, "Token di conferma non valido.", http.StatusUnauthorized)
			return
		}
		io.Copy(io.Discard, r.Body)
		if !s.transferDone.Load() {
			http.Error(w, "Nessun download completato da confermare.", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		<-r.Context().Done()
		s.finishConfirmed()
	})
	mux.HandleFunc("POST /failed", func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r) {
			http.Error(w, "Token di conferma non valido.", http.StatusUnauthorized)
			return
		}
		io.Copy(io.Discard, r.Body)
		s.invalidateAttempt()
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func (s *share) authorized(r *http.Request) bool {
	const prefix = "Bearer "
	authorization := r.Header.Get("Authorization")
	if !strings.HasPrefix(authorization, prefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(authorization[len(prefix):]), []byte(s.token)) == 1
}

func (s *share) beginAttempt() (uint64, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.finished.Load() || s.sending.Load() {
		return 0, false
	}
	id := s.attempt.Add(1)
	s.sending.Store(true)
	s.sent.Store(0)
	s.transferDone.Store(false)
	return id, true
}

func (s *share) finishAttempt(id uint64, ok bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.finished.Load() || s.attempt.Load() != id {
		return
	}
	if !ok {
		s.sent.Store(0)
		s.transferDone.Store(false)
		s.sending.Store(false)
		return
	}
	s.transferDone.Store(true)
}

func (s *share) invalidateAttempt() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.finished.Load() {
		return
	}
	s.attempt.Add(1)
	s.sent.Store(0)
	s.transferDone.Store(false)
	s.sending.Store(false)
}

func (s *share) finishConfirmed() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if !s.transferDone.Load() || s.finished.Load() {
		return
	}
	s.finished.Store(true)
	s.finishOnce.Do(func() { close(s.delivered) })
}

type transfer struct {
	*share
	command string
	done    chan struct{}
	err     error
}

func startTransfer(ctx context.Context, path string) (*transfer, error) {
	return startTransferWithTailcat(ctx, path, &tailcat.Server{Logf: func(string, ...any) {}})
}

func startTransferWithTailcat(ctx context.Context, path string, tunnel *tailcat.Server) (*transfer, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := checkFile(info); err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err != nil || checkFile(info) != nil {
		file.Close()
		return nil, fmt.Errorf("impossibile leggere il file scelto")
	}
	startup, endStartup := context.WithTimeout(ctx, 25*time.Second)
	defer endStartup()
	listener, err := tunnel.Listen(startup, "tcp", ":80")
	if err != nil {
		tunnel.Close()
		file.Close()
		return nil, fmt.Errorf("connessione a Tailcat: %w", err)
	}
	s := newShare(info.Name(), file, info.Size())
	t := &transfer{
		share:   s,
		command: recipientURL(tunnel.TailcatAddr(), s.name, s.token),
		done:    make(chan struct{}),
	}
	server := &http.Server{Handler: t.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		defer close(t.done)
		defer file.Close()
		defer tunnel.Close()
		defer server.Close()
		finished := make(chan error, 1)
		go func() { finished <- server.Serve(listener) }()
		select {
		case <-t.delivered:
			t.err = shutdownTransfer(server, tunnel)
		case t.err = <-finished:
		case <-ctx.Done():
			select {
			case <-t.delivered:
				t.err = shutdownTransfer(server, tunnel)
			default:
				t.err = ctx.Err()
				server.Close()
			}
		}
	}()
	return t, nil
}

func shutdownTransfer(server *http.Server, tunnel *tailcat.Server) error {
	closing, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(closing); err != nil {
		server.Close()
		return err
	}
	draining, cancelDrain := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelDrain()
	tunnel.DrainTCP(draining)
	return nil
}

func checkFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("scegli un file regolare")
	}
	if info.Size() > maxFileSize {
		return fmt.Errorf("il file è troppo grande (massimo 2 TB)")
	}
	return nil
}

func recipientURL(address tailcat.Addr, name, token string) string {
	query := url.Values{}
	query.Set("name", name)
	query.Set("token", token)
	return "https://vroby65.github.io/tailtransfert/#" + string(address) + "?" + query.Encode()
}
