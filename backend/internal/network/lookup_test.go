package network

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// TestLookupHostIPs_ContextAlreadyDone verifies that a finished context is
// rejected before the lookup seam is ever invoked. The seam is a package
// variable, so these subtests must not call t.Parallel.
func TestLookupHostIPs_ContextAlreadyDone(t *testing.T) {
	tests := []struct {
		name    string
		makeCtx func() (context.Context, context.CancelFunc)
		wantErr error
	}{
		{
			name: "canceled",
			makeCtx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			wantErr: context.Canceled,
		},
		{
			name: "deadline already passed",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			wantErr: context.DeadlineExceeded,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := lookupIPAddr
			lookupIPAddr = func(_ context.Context, _ string) ([]net.IPAddr, error) {
				t.Fatal("lookup should not have started")
				return nil, nil
			}
			t.Cleanup(func() { lookupIPAddr = prev })

			ctx, cancel := tt.makeCtx()
			defer cancel()

			ips, err := LookupHostIPs(ctx, "example.com")
			if err == nil {
				t.Fatalf("expected error for finished context, got ips=%v", ips)
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("expected error wrapping %v, got: %v", tt.wantErr, err)
			}
			if ips != nil {
				t.Fatalf("expected nil ips on error, got %v", ips)
			}
		})
	}
}

// TestLookupHostIPs_LiveContextUsesSeam verifies that a live context passes
// through to the seam and returns its result unchanged.
func TestLookupHostIPs_LiveContextUsesSeam(t *testing.T) {
	want := []net.IPAddr{{IP: net.ParseIP("203.0.113.10")}, {IP: net.ParseIP("203.0.113.11")}}

	prev := lookupIPAddr
	var calledHost string
	lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
		calledHost = host
		return want, nil
	}
	t.Cleanup(func() { lookupIPAddr = prev })

	got, err := LookupHostIPs(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calledHost != "example.com" {
		t.Fatalf("expected seam called with example.com, got %q", calledHost)
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d results, got %d", len(want), len(got))
	}
	for i := range want {
		if !got[i].IP.Equal(want[i].IP) {
			t.Fatalf("result %d: expected %v, got %v", i, want[i].IP, got[i].IP)
		}
	}
}
