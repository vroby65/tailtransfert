package main

import (
	"bufio"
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
	"regexp"
	"strings"
	"time"

	"github.com/cloudflare/cloudflared/cmd/cloudflared/cliutil"
	"github.com/cloudflare/cloudflared/cmd/cloudflared/tunnel"
	"github.com/cloudflare/cloudflared/cmd/cloudflared/updater"
	"github.com/urfave/cli/v2"
)

const receiverPage = "https://vroby65.github.io/tailtransfert/"

var (
	tunnelHost                = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com\b`)
	provisioningStatus        = regexp.MustCompile(`quick tunnel provisioning failed with status ([0-9]{3})\b`)
	errQuickTunnelRateLimited = errors.New("Cloudflare limita temporaneamente la creazione dei tunnel (HTTP 429). Attendi qualche minuto prima di riprovare.")
)

func quickTunnelProvisioningError(line string) error {
	match := provisioningStatus.FindStringSubmatch(line)
	if match == nil {
		return nil
	}
	if match[1] == "429" {
		return errQuickTunnelRateLimited
	}
	return fmt.Errorf("Cloudflare ha rifiutato l'apertura del tunnel (HTTP %s)", match[1])
}

// Run the official connector in a child of the same executable.
func runConnector(config, origin string) error {
	info := cliutil.GetBuildInfo("", "2026.12.2")
	tunnel.Init(info, make(chan struct{}))
	updater.Init(info)
	app := cli.App{Name: "cloudflared", Commands: tunnel.Commands()}
	os.Setenv("QUIC_GO_DISABLE_ECN", "1")
	return app.Run([]string{"cloudflared", "tunnel", "--config", config,
		"--no-autoupdate", "--url", origin})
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
		// Il DNS locale può conservare la risposta negativa ricevuta prima della pubblicazione.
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
		return nil, errors.New("il DNS pubblico non ha ancora un indirizzo raggiungibile per il tunnel")
	}
	return &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (p *panel) tunnel(file *sharedFile) error {
	receiver, err := url.Parse(receiverPage)
	if err != nil {
		return err
	}
	receiverOrigin := receiver.Scheme + "://" + receiver.Host
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	route := "/d/" + rand.Text()
	server := &http.Server{Handler: file.handler(route, receiverOrigin), ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	work, err := os.MkdirTemp("", "tailtransfert-tunnel-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	config := filepath.Join(work, "cloudflared.yml")
	if err := os.WriteFile(config, []byte("loglevel: info\n"), 0600); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "--connector", config, "http://"+listener.Addr().String())
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	ready, done := make(chan string, 1), make(chan struct{})
	var connectorErr error
	go func() {
		defer close(done)
		var host string
		var provisioningErr error
		registered, announced := false, false
		scan := bufio.NewScanner(output)
		for scan.Scan() {
			line := scan.Text()
			if err := quickTunnelProvisioningError(line); err != nil {
				provisioningErr = err
			}
			if host == "" {
				host = tunnelHost.FindString(line)
			}
			registered = registered || strings.Contains(line, "Registered tunnel connection")
			if host != "" && registered && !announced {
				ready <- host
				announced = true
			}
		}
		connectorErr = cmd.Wait()
		if provisioningErr != nil {
			connectorErr = provisioningErr
		}
	}()
	defer func() { cancel(); <-done }()
	startup, endStartup := context.WithTimeout(ctx, 70*time.Second)
	defer endStartup()
	var address string
	select {
	case host := <-ready:
		address = host + route
	case <-done:
		if connectorErr == nil {
			return errors.New("Cloudflare ha chiuso il tunnel durante l'avvio")
		}
		return fmt.Errorf("apertura del tunnel: %w", connectorErr)
	case <-startup.Done():
		return errors.New("Cloudflare non ha aperto il tunnel HTTPS")
	}
	p.mu.Lock()
	p.state.Phase = "opening"
	p.mu.Unlock()
	client := tunnelProbe()
	defer client.CloseIdleConnections()
	for startup.Err() == nil {
		request, err := http.NewRequestWithContext(startup, http.MethodHead, address, nil)
		if err != nil {
			return err
		}
		request.Header.Set("Origin", receiverOrigin)
		response, err := client.Do(request)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK && response.Header.Get("Content-Type") == wireType && response.Header.Get("Access-Control-Allow-Origin") == receiverOrigin {
				p.mu.Lock()
				p.state.Phase, p.state.URL = "ready", shareLink(address, file.key)
				p.mu.Unlock()
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-done:
					return errors.New("il tunnel Cloudflare si è chiuso")
				}
			}
		}
		select {
		case <-done:
			return errors.New("il tunnel Cloudflare si è chiuso")
		case <-startup.Done():
		case <-time.After(time.Second):
		}
	}
	return errors.New("il link HTTPS cifrato non risponde")
}
