package main

import (
	"errors"
	"syscall"
	"testing"
)

type failingOutputWriter struct{}

func (failingOutputWriter) Write([]byte) (int, error) {
	return 0, syscall.EPIPE
}

func TestWriteCLIOutputReportsClosedPipe(t *testing.T) {
	if err := writeCLIOutput(failingOutputWriter{}, "requested data"); !errors.Is(err, syscall.EPIPE) {
		t.Fatalf("writeCLIOutput error = %v, want EPIPE", err)
	}
}
