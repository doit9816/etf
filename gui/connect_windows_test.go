//go:build windows

package main

import (
	"context"
	"testing"
)

func TestConnectButtonCancelsPendingAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := &etfGUI{busy: true, connectCancel: cancel}
	g.onConnectToggle()
	if ctx.Err() != context.Canceled || !g.busy {
		t.Fatal("second click should cancel without starting another network")
	}
}
