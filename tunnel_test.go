package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestQuickTunnelProvisioningError(t *testing.T) {
	limited := "quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed"
	if got := quickTunnelProvisioningError(limited); !errors.Is(got, errQuickTunnelRateLimited) {
		t.Fatalf("limite di apertura ignorato: %v", got)
	}
	if got := quickTunnelProvisioningError("quick tunnel provisioning failed with status 503"); got == nil || errors.Is(got, errQuickTunnelRateLimited) {
		t.Fatalf("errore 503 classificato male: %v", got)
	}
	if got := quickTunnelProvisioningError("INF Registered tunnel connection"); got != nil {
		t.Fatalf("log informativo interpretato come errore: %v", got)
	}
}

func TestRetryQuickTunnel(t *testing.T) {
	p := &panel{ctx: context.Background(), state: panelState{Name: "prova.txt", Phase: "connecting"}}
	attempts := 0
	err := p.openWithRetry(0, func() error {
		attempts++
		if attempts == 1 {
			return errQuickTunnelRateLimited
		}
		return nil
	})
	if err != nil || attempts != 2 || p.state.Name != "prova.txt" || p.state.Phase != "connecting" {
		t.Fatalf("riprova fallita: tentativi=%d, stato=%+v, errore=%v", attempts, p.state, err)
	}
	attempts = 0
	err = p.openWithRetry(0, func() error {
		attempts++
		return errQuickTunnelRateLimited
	})
	if attempts != 2 || !errors.Is(err, errQuickTunnelRateLimited) {
		t.Fatalf("riprova non limitata: tentativi=%d, errore=%v", attempts, err)
	}
}

func TestCancelQuickTunnelRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &panel{ctx: ctx}
	attempts := 0
	err := p.openWithRetry(time.Minute, func() error {
		attempts++
		cancel()
		return errQuickTunnelRateLimited
	})
	if attempts != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("secondo tentativo dopo la chiusura: tentativi=%d, errore=%v", attempts, err)
	}
}
