package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestFunnelCommands(t *testing.T) {
	if got, want := funnelArgs("/d/ABCDEFGHIJKLMNOPQRSTUVWXYZ", "http://127.0.0.1:4321"), []string{
		"funnel", "--yes", "--https=443", "--set-path=/d/ABCDEFGHIJKLMNOPQRSTUVWXYZ", "http://127.0.0.1:4321",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("comando Funnel errato: %v", got)
	}
	if got, want := funnelOffArgs("/d/ABCDEFGHIJKLMNOPQRSTUVWXYZ"), []string{
		"funnel", "--https=443", "--set-path=/d/ABCDEFGHIJKLMNOPQRSTUVWXYZ", "off",
	}; !reflect.DeepEqual(got, want) {
		t.Fatalf("comando di revoca errato: %v", got)
	}
}

func TestAuthorizationURL(t *testing.T) {
	var opened []string
	output := &funnelOutput{onURL: func(address string) { opened = append(opened, address) }}
	for _, chunk := range []string{
		"Per abilitare Funnel consulta https://tailscale.com/kb/1223/funnel\n   https://",
		"login.tailscale.com/f/funnel?node=n123\n",
		"https://example.com/altro\n",
	} {
		if _, err := output.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"https://login.tailscale.com/f/funnel?node=n123"}
	if !reflect.DeepEqual(opened, want) {
		t.Fatalf("URL di autorizzazione errato: %v", opened)
	}
}

func TestAuthorizationURLWaitsForWhitespace(t *testing.T) {
	opened := false
	output := &funnelOutput{onURL: func(string) { opened = true }}
	output.Write([]byte("https://login.tailscale.com/f/funnel?node=n123"))
	if opened {
		t.Fatal("URL incompleto aperto prima della fine della riga")
	}
	output.Write([]byte("\n"))
	if !opened {
		t.Fatal("URL di autorizzazione completo non aperto")
	}
}

func TestDeactivateFunnel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lo script finto richiede una shell Unix")
	}
	directory := t.TempDir()
	arguments := filepath.Join(directory, "args")
	executable := filepath.Join(directory, "tailscale")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$TAILTRANSFERT_ARGS_FILE\"\n"
	if err := os.WriteFile(executable, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAILTRANSFERT_ARGS_FILE", arguments)
	route := "/d/ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	deactivateFunnel(executable, route)
	data, err := os.ReadFile(arguments)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Split(strings.TrimSpace(string(data)), "\n"), funnelOffArgs(route); !reflect.DeepEqual(got, want) {
		t.Fatalf("revoca automatica errata: %v", got)
	}
}

func TestValidTailscaleHostname(t *testing.T) {
	for _, hostname := range []string{
		"pc.tail1234.ts.net",
		"pc.personale.ts.net",
	} {
		if !validTailscaleHostname(hostname) {
			t.Errorf("nome Tailscale valido rifiutato: %q", hostname)
		}
	}
	for _, hostname := range []string{
		"",
		"ts.net",
		"pc.ts.net",
		"pc.trycloudflare.com",
		"pc.bad_label.ts.net",
		"-pc.tail1234.ts.net",
	} {
		if validTailscaleHostname(hostname) {
			t.Errorf("nome non Tailscale accettato: %q", hostname)
		}
	}
}
