package hm

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestObsReadyFailureClosesListener(t *testing.T) {
	want := errors.New("cannot publish URL")
	var address string
	err := serveObsReady(context.Background(), "127.0.0.1:0", http.NotFoundHandler(), func(bound string) error {
		address = bound
		return want
	})
	if !errors.Is(err, want) || address == "" {
		t.Fatalf("ready: address=%q err=%v", address, err)
	}
	l, err := net.Listen("tcp4", address)
	if err != nil {
		t.Fatalf("listener leaked after reporting failure: %v", err)
	}
	_ = l.Close()
}
