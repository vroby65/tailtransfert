package main

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tailscale/tailcat"
)

type share struct {
	name      string
	file      io.ReaderAt
	size      int64
	sending   atomic.Bool
	sent      atomic.Int64
	delivered chan struct{}
}

func newShare(name string, file io.ReaderAt, size int64) *share {
	return &share{name: strings.ToValidUTF8(name, "�"), file: file, size: size, delivered: make(chan struct{})}
}

type progressWriter struct {
	io.Writer
	sent *atomic.Int64
}

func (w progressWriter) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	w.sent.Add(int64(n))
	return n, err
}

func (s *share) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && !s.sending.CompareAndSwap(false, true) {
			http.Error(w, "La condivisione è già in corso.", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": s.name}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(s.size, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		w.Header().Set("Connection", "close")
		s.sent.Store(0)
		_, err := io.Copy(progressWriter{w, &s.sent}, io.NewSectionReader(s.file, 0, s.size))
		if err != nil || s.sent.Load() != s.size || r.Context().Err() != nil || http.NewResponseController(w).Flush() != nil {
			s.sent.Store(0)
			s.sending.Store(false)
			return
		}
		close(s.delivered)
	})
	return mux
}

type transfer struct {
	*share
	command string
	done    chan struct{}
	err     error
}

func startTransfer(ctx context.Context, path string) (*transfer, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("scegli un file regolare")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("impossibile leggere il file scelto")
	}
	tunnel := &tailcat.Server{Logf: func(string, ...any) {}}
	startup, endStartup := context.WithTimeout(ctx, 25*time.Second)
	defer endStartup()
	listener, err := tunnel.Listen(startup, "tcp", ":80")
	if err != nil {
		tunnel.Close()
		file.Close()
		return nil, fmt.Errorf("connessione a Tailcat: %w", err)
	}
	t := &transfer{
		share:   newShare(info.Name(), file, info.Size()),
		command: recipientURL(tunnel.TailcatAddr()),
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
		case <-ctx.Done():
			t.err = ctx.Err()
		case t.err = <-finished:
		case <-t.delivered:
			closing, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := server.Shutdown(closing); err != nil {
				t.err = err
				return
			}
			// Let Tailcat deliver any bytes still queued in its userspace TCP stack.
			tunnel.DrainTCP(closing)
		}
	}()
	return t, nil
}

func recipientURL(address tailcat.Addr) string {
	return "https://vroby65.github.io/tailtransfert/#" + string(address)
}
