package main

import (
	"os"
	"syscall"
	"testing"
)

func TestInstallRejectsFIFOOwnershipMarker(t *testing.T) {
	testInstallRejectsMarker(t, "fifo", os.ModeNamedPipe, func(t *testing.T, marker string) {
		if err := syscall.Mkfifo(marker, 0600); err != nil {
			t.Fatal(err)
		}
		reader, err := syscall.Open(marker, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			defer syscall.Close(reader)
			var b [1]byte
			if n, err := syscall.Read(reader, b[:]); err != nil || n != 0 {
				t.Errorf("expected untouched marker FIFO, read %d bytes: %v", n, err)
			}
		})
	})
}
