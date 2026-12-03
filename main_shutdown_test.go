package main

import (
	"errors"
	"fmt"
	"io"
	"net/rpc"
	"testing"
)

func TestBackendGoneOnShutdown(t *testing.T) {
	for _, e := range []error{io.EOF, io.ErrUnexpectedEOF, rpc.ErrShutdown, fmt.Errorf("x: %w", io.ErrUnexpectedEOF)} {
		if !backendGoneOnShutdown(e) {
			t.Errorf("%v should be normal", e)
		}
	}
	if backendGoneOnShutdown(errors.New("boom")) {
		t.Error("real error treated as normal")
	}
}
