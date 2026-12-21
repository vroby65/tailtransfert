package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	sending uint32 = iota
	sent
	interrupted
)

const (
	chunkSize = 1 << 20
	tagSize   = 16
	wireType  = "application/vnd.tailtransfert.encrypted"
)

type downloadProgress struct {
	sent  atomic.Int64
	state atomic.Uint32
}

type sharedFile struct {
	name   string
	size   int64
	source io.ReaderAt
	key    [32]byte
	latest atomic.Pointer[downloadProgress]
}

type fileHeader struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func responseCipher(key [32]byte, salt []byte) (cipher.AEAD, error) {
	sessionKey, err := hkdf.Key(sha256.New, key[:], salt, "Tailtransfert v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(sessionKey)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func recordNonce(index uint64) []byte {
	var nonce [12]byte
	binary.BigEndian.PutUint64(nonce[4:], index)
	return nonce[:]
}

func (f *sharedFile) handler(route, receiverOrigin string) http.Handler {
	mux := http.NewServeMux()
	metadata, _ := json.Marshal(fileHeader{strings.ToValidUTF8(f.name, "�"), f.size})
	records := f.size / chunkSize
	if f.size%chunkSize > 0 {
		records++
	}
	wireSize := 40 + int64(len(metadata)+tagSize) + f.size + records*tagSize
	mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Origin")
		if receiverOrigin != "" && r.Header.Get("Origin") == receiverOrigin {
			w.Header().Set("Access-Control-Allow-Origin", receiverOrigin)
		}
		w.Header().Set("Content-Type", wireType)
		w.Header().Set("Content-Length", strconv.FormatInt(wireSize, 10))
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method == http.MethodHead {
			return
		}
		// Una chiave diversa per ogni risposta permette di ripartire dal nonce zero.
		var prefix [40]byte
		copy(prefix[:4], "TTF1")
		rand.Read(prefix[4:36])
		cipher, err := responseCipher(f.key, prefix[4:36])
		if err != nil {
			w.Header().Del("Content-Length")
			http.Error(w, "Cifratura non disponibile", http.StatusInternalServerError)
			return
		}
		binary.BigEndian.PutUint32(prefix[36:], uint32(len(metadata)+tagSize))
		progress := new(downloadProgress)
		f.latest.Store(progress)
		defer progress.state.CompareAndSwap(sending, interrupted)
		if _, err := w.Write(prefix[:]); err != nil {
			return
		}
		if _, err := w.Write(cipher.Seal(nil, recordNonce(0), metadata, nil)); err != nil {
			return
		}
		reader := io.NewSectionReader(f.source, 0, f.size)
		buffer := make([]byte, chunkSize+tagSize)
		for index, remaining := uint64(1), f.size; remaining > 0; index++ {
			size := min(remaining, chunkSize)
			if _, err := io.ReadFull(reader, buffer[:size]); err != nil || r.Context().Err() != nil {
				return
			}
			if _, err := w.Write(cipher.Seal(buffer[:0], recordNonce(index), buffer[:size], nil)); err != nil {
				return
			}
			progress.sent.Add(size)
			remaining -= size
		}
		progress.state.Store(sent)
	})
	return mux
}
