package testport

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// A quiet address refuses connections, then can be listened on; the system gives its ports to nobody by itself.
func TestQuiet(t *testing.T) {
	addr := Quiet(t)
	if c, err := net.DialTimeout("tcp", addr, time.Second); !errors.Is(err, syscall.ECONNREFUSED) {
		if err == nil {
			c.Close()
		}
		t.Errorf("before listening: %v, want connection refused", err)
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	for range 200 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if p := l.Addr().(*net.TCPAddr).Port; p >= first && p <= last {
			t.Fatalf("the system gave port %d, in the quiet range", p)
		}
	}
}
