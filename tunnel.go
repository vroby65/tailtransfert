package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const receiverPage = "https://vroby65.github.io/tailtransfert/"

type tailscaleStatus struct {
	BackendState string `json:"BackendState"`
	Self         struct {
		DNSName string `json:"DNSName"`
	} `json:"Self"`
}

func tailscaleExecutable() (string, error) {
	if executable, err := exec.LookPath("tailscale"); err == nil {
		return executable, nil
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
			filepath.Join(os.Getenv("HOME"), "Applications", "Tailscale.app", "Contents", "MacOS", "Tailscale"),
		}
	case "windows":
		for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
			if base != "" {
				candidates = append(candidates, filepath.Join(base, "Tailscale", "tailscale.exe"))
			}
		}
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("Tailscale non è installato sul PC mittente. Installalo, accedi e riprova.")
}

func validTailscaleHostname(hostname string) bool {
	labels := strings.Split(hostname, ".")
	if len(labels) < 4 || labels[len(labels)-2] != "ts" || labels[len(labels)-1] != "net" {
		return false
	}
	for _, label := range labels {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, character := range label {
			if character != '-' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
				return false
			}
		}
	}
	return true
}

func tailscaleName(ctx context.Context) (string, string, error) {
	executable, err := tailscaleExecutable()
	if err != nil {
		return "", "", err
	}
	statusCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(statusCtx, executable, "status", "--json")
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", errors.New("Tailscale non risponde. Avvialo e accedi all'account sul PC mittente.")
	}
	var status tailscaleStatus
	if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
		return "", "", errors.New("Tailscale ha restituito uno stato non valido.")
	}
	if status.BackendState != "Running" {
		return "", "", errors.New("Tailscale non è connesso. Apri Tailscale, accedi e autorizza questo dispositivo.")
	}
	hostname := strings.ToLower(strings.TrimSuffix(status.Self.DNSName, "."))
	if !validTailscaleHostname(hostname) {
		return "", "", errors.New("Tailscale non ha un nome MagicDNS valido. Abilita MagicDNS e HTTPS per il tailnet.")
	}
	return executable, hostname, nil
}

func funnelArgs(route, target string) []string {
	return []string{"funnel", "--yes", "--https=443", "--set-path=" + route, target}
}

func funnelOffArgs(route string) []string {
	return []string{"funnel", "--https=443", "--set-path=" + route, "off"}
}

func deactivateFunnel(executable, route string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, executable, funnelOffArgs(route)...).Run()
}

type funnelOutput struct {
	mu     sync.Mutex
	buffer []byte
	found  bool
	onURL  func(string)
}

func (o *funnelOutput) Write(data []byte) (int, error) {
	o.mu.Lock()
	o.buffer = append(o.buffer, data...)
	var authorization string
	if !o.found {
		if authorization = authorizationURL(string(o.buffer)); authorization != "" {
			o.found = true
		}
	}
	if len(o.buffer) > 8192 {
		o.buffer = append(o.buffer[:0], o.buffer[len(o.buffer)-8192:]...)
	}
	o.mu.Unlock()
	if authorization != "" && o.onURL != nil {
		o.onURL(authorization)
	}
	return len(data), nil
}

func (o *funnelOutput) tail(limit int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	data := o.buffer
	if len(data) > limit {
		data = data[len(data)-limit:]
	}
	return strings.TrimSpace(string(data))
}

func authorizationURL(output string) string {
	lines := strings.Split(output, "\n")
	for _, line := range lines[:len(lines)-1] {
		address := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		parsed, err := url.Parse(address)
		if err == nil && parsed.Scheme == "https" && parsed.Host != "" {
			return address
		}
	}
	return ""
}

func shareLink(public string, key [32]byte) string {
	fragment := url.Values{"file": {public}, "chiave": {base64.RawURLEncoding.EncodeToString(key[:])}}
	return receiverPage + "#" + fragment.Encode()
}

func tunnelProbe() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		// Il DNS locale può conservare una risposta negativa o risolvere il nome verso la LAN Tailscale.
		for _, recordType := range []string{"A", "AAAA"} {
			query := url.Values{"name": {host}, "type": {recordType}}
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://dns.google/resolve?"+query.Encode(), nil)
			if err != nil {
				return nil, err
			}
			request.Header.Set("Accept", "application/dns-json")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				return nil, err
			}
			var dns struct {
				Answer []struct{ Data string }
			}
			err = json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&dns)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK {
				continue
			}
			for _, answer := range dns.Answer {
				if net.ParseIP(answer.Data) != nil {
					dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
					if connection, err := dialer.DialContext(ctx, network, net.JoinHostPort(answer.Data, port)); err == nil {
						return connection, nil
					}
				}
			}
		}
		return nil, errors.New("il DNS pubblico non ha ancora un indirizzo raggiungibile per il Funnel")
	}
	return &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (p *panel) tunnel(file *sharedFile) error {
	receiver, err := url.Parse(receiverPage)
	if err != nil {
		return err
	}
	receiverOrigin := receiver.Scheme + "://" + receiver.Host
	executable, hostname, err := tailscaleName(p.ctx)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	route := "/d/" + rand.Text()
	server := &http.Server{Handler: file.handler("/{$}", receiverOrigin), ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	ctx, cancel := context.WithCancel(p.ctx)
	p.mu.Lock()
	p.state.Phase = "opening"
	p.mu.Unlock()
	authorized := make(chan struct{}, 1)
	output := &funnelOutput{onURL: func(address string) {
		p.mu.Lock()
		if p.state.Phase == "opening" {
			p.state.Phase, p.state.AuthorizationURL = "authorizing", address
		}
		p.mu.Unlock()
		openBrowser(address)
		authorized <- struct{}{}
	}}
	command := exec.CommandContext(ctx, executable, funnelArgs(route, "http://"+listener.Addr().String())...)
	command.Stdout = output
	command.Stderr = output
	if err := command.Start(); err != nil {
		cancel()
		return err
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = command.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			command.Process.Kill()
			<-done
		}
		deactivateFunnel(executable, route)
	}()
	startup := time.NewTimer(70 * time.Second)
	defer startup.Stop()
	startupExpired := startup.C
	address := "https://" + hostname + route
	client := tunnelProbe()
	defer client.CloseIdleConnections()
	for {
		requestCtx, cancelRequest := context.WithTimeout(ctx, 6*time.Second)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodHead, address, nil)
		if err != nil {
			cancelRequest()
			return err
		}
		request.Header.Set("Origin", receiverOrigin)
		response, err := client.Do(request)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK && response.Header.Get("Content-Type") == wireType && response.Header.Get("Access-Control-Allow-Origin") == receiverOrigin {
				cancelRequest()
				p.mu.Lock()
				p.state.Phase, p.state.URL, p.state.AuthorizationURL = "ready", shareLink(address, file.key), ""
				p.mu.Unlock()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-done:
					return errors.New("Tailscale ha chiuso il Funnel")
				}
			}
		}
		cancelRequest()
		select {
		case <-authorized:
			startupExpired = nil
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			message := output.tail(500)
			if message != "" {
				return fmt.Errorf("apertura del Funnel: %s", message)
			}
			if waitErr != nil {
				return fmt.Errorf("apertura del Funnel: %w", waitErr)
			}
			return errors.New("Tailscale ha chiuso il Funnel durante l'avvio")
		case <-startupExpired:
			return errors.New("Tailscale non ha aperto il Funnel entro 70 secondi. Verifica di aver autorizzato Funnel nel browser.")
		case <-time.After(time.Second):
		}
	}
}
