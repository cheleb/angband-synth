package main

import (
	"os"
	"strings"
	"testing"
)

// exec -T passes stdin on only when it has input to give: piped or redirected, never a terminal (which never ends,
// so claude -p would wait for it). A terminal is checked by hand under script(1): the tests have none.
func TestSendsInput(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for name, c := range map[string]struct {
		in   any
		want bool
	}{
		"a pipe":    {r, true},
		"/dev/null": {f, true},
		"a reader":  {strings.NewReader("x"), true},
		"no stdin":  {nil, false},
	} {
		in, _ := c.in.(interface{ Read([]byte) (int, error) })
		if got := sendsInput(in); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
