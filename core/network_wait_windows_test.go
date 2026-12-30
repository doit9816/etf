//go:build windows

package core

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLateAddressAfterTimeout(t *testing.T) {
	start := time.Unix(1, 0)
	ticks := make(chan time.Time, 3)
	for _, secs := range []int{60, 90, 125} {
		ticks <- start.Add(time.Duration(secs) * time.Second)
	}
	close(ticks)
	probes := 0
	var last time.Duration
	ip, err := waitForAddress(context.Background(), start, ticks, func() string {
		probes++
		if probes == 4 {
			return "10.126.126.2"
		}
		return ""
	}, func(d time.Duration) { last = d })
	if err != nil || ip != "10.126.126.2" || last != 90*time.Second {
		t.Fatalf("ip=%s time=%v err=%v", ip, last, err)
	}
}

func TestAddressWaitCancelAndRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := 0
	ip, err := waitForAddress(ctx, time.Now(), nil, func() string { polls++; return "" }, func(time.Duration) { cancel() })
	if !errors.Is(err, context.Canceled) || ip != "" || polls != 1 {
		t.Fatalf("%q %v after %d probes", ip, err, polls)
	}
	ip, err = waitForAddress(context.Background(), time.Now(), nil, func() string { return "10.126.126.2" }, nil)
	if err != nil || ip != "10.126.126.2" {
		t.Fatal("retry", ip, err)
	}
}
