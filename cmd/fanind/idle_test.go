package main

import (
	"context"
	"net"
	"net/http"
	"testing"
)

// UI-R08: the HTTP server closes a keep-alive connection that sits idle.
func TestUIR08ServerHasAnIdleTimeout(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler(), func(net.Listener) context.Context { return context.Background() })
	if srv.IdleTimeout != IdleTimeout || srv.IdleTimeout <= 0 {
		t.Errorf("IdleTimeout = %v, want the positive constant %v", srv.IdleTimeout, IdleTimeout)
	}
	if srv.ReadHeaderTimeout != ShutdownGrace {
		t.Errorf("ReadHeaderTimeout = %v, want %v", srv.ReadHeaderTimeout, ShutdownGrace)
	}
}
