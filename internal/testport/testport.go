// Package testport gives tests a port where nothing listens yet.
package testport

import (
	"math/rand/v2"
	"net"
	"strconv"
	"testing"
)

// The ports the system hands out by itself (a listener on port 0, an outgoing connection) start at 32768 on Linux, at
// 49152 on macOS; NodePorts at 30000. Below, a port is only taken by who asks for that very one.
const first, last = 20000, 29999

// Quiet is an address of 127.0.0.1 where nothing listens, and where no other test's server lands while this one
// expects silence. (A port found with a listener on port 0, then closed, is anyone's: packages are tested in parallel.)
func Quiet(t *testing.T) string {
	t.Helper()
	var err error
	for range 20 {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(first+rand.IntN(last-first+1)))
		var l net.Listener
		if l, err = net.Listen("tcp", addr); err == nil {
			_ = l.Close()
			return addr
		}
	}
	t.Fatalf("no free port between %d and %d: %v", first, last, err)
	return ""
}
