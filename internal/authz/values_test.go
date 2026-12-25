package authz

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// kubeletDir writes values the way the kubelet's atomic writer does: a new timestamped directory, a ..data_tmp
// link to it renamed over ..data, then a <key> → ..data/<key> link per key (stale ones removed).
type kubeletDir struct {
	t   *testing.T
	dir string
	n   int
}

func (k *kubeletDir) write(values map[string]string) string {
	k.t.Helper()
	k.n++
	ts := fmt.Sprintf("..2026_12_02_22_00_%02d.%d", k.n, k.n)
	if err := os.Mkdir(filepath.Join(k.dir, ts), 0o755); err != nil {
		k.t.Fatal(err)
	}
	for key, v := range values {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(k.dir, ts, key)), 0o755); err != nil {
			k.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(k.dir, ts, key), []byte(v), 0o644); err != nil {
			k.t.Fatal(err)
		}
	}
	k.swap(ts, values)
	return ts
}

// swap links each top-level name (users, for users/<id>/<KEY>) to ..data/<name>, as the kubelet does.
func (k *kubeletDir) swap(ts string, values map[string]string) {
	top := map[string]bool{}
	for key := range values {
		top[strings.SplitN(key, "/", 2)[0]] = true
	}
	tmp := filepath.Join(k.dir, "..data_tmp")
	_ = os.Remove(tmp)
	if err := os.Symlink(ts, tmp); err != nil {
		k.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(k.dir, kubeletDataLink)); err != nil {
		k.t.Fatal(err)
	}
	entries, _ := os.ReadDir(k.dir)
	for _, e := range entries {
		if e.Name()[0] != '.' {
			if !top[e.Name()] {
				_ = os.Remove(filepath.Join(k.dir, e.Name()))
			}
		}
	}
	for key := range top {
		link := filepath.Join(k.dir, key)
		if _, err := os.Lstat(link); err != nil {
			if err := os.Symlink(filepath.Join(kubeletDataLink, key), link); err != nil {
				k.t.Fatal(err)
			}
		}
	}
}

type changes struct {
	mu  sync.Mutex
	got [][]string
}

func (c *changes) add(keys []string) { c.mu.Lock(); c.got = append(c.got, keys); c.mu.Unlock() }
func (c *changes) all() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]string(nil), c.got...)
}

// settle waits a few poll intervals.
func settle() { time.Sleep(60 * time.Millisecond) }

// wait waits until the reports are exactly want. A loaded CI runner can take far longer than a few poll intervals to
// see a change, so it polls up to a generous deadline, then settles to catch a report too many.
func (c *changes) wait(t *testing.T, want [][]string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); len(c.all()) < len(want) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	settle()
	if got := c.all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func startWatch(t *testing.T, dir string) *changes {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c := &changes{}
	go WatchValues(ctx, dir, 5*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)), c.add)
	settle()
	return c
}

func TestWatchValuesKubeletSwap(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(map[string]string{"GITHUB_TOKEN": "one", "ANTHROPIC_API_KEY": "a"})
	c := startWatch(t, k.dir)

	// The same content in a new directory (ESO rewrites the Secret on each refresh): no change reported.
	k.write(map[string]string{"GITHUB_TOKEN": "one", "ANTHROPIC_API_KEY": "a"})
	settle()
	if got := c.all(); len(got) != 0 {
		t.Fatalf("an identical swap reported %v", got)
	}

	// One value changes: only its key is reported, and reading through the links gives the new value.
	k.write(map[string]string{"GITHUB_TOKEN": "two", "ANTHROPIC_API_KEY": "a"})
	c.wait(t, [][]string{{"GITHUB_TOKEN"}})
	if b, _ := os.ReadFile(filepath.Join(k.dir, "GITHUB_TOKEN")); string(b) != "two" {
		t.Fatalf("GITHUB_TOKEN reads %q", b)
	}

	// A key removed, another added.
	k.write(map[string]string{"GITHUB_TOKEN": "two", "GITHUB_APP_PRIVATE_KEY": "pem"})
	c.wait(t, [][]string{{"GITHUB_TOKEN"}, {"ANTHROPIC_API_KEY", "GITHUB_APP_PRIVATE_KEY"}})
}

func TestWatchValuesIgnoresAHalfWrittenDirectory(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(map[string]string{"GITHUB_TOKEN": "one", "ANTHROPIC_API_KEY": "a"})
	c := startWatch(t, k.dir)

	// The kubelet has written part of the next directory but not swapped ..data yet.
	next := filepath.Join(k.dir, "..2026_12_02_22_59_59.99")
	if err := os.Mkdir(next, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(next, "GITHUB_TOKEN"), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	if got := c.all(); len(got) != 0 {
		t.Fatalf("a directory not yet swapped in was read: %v", got)
	}
	// Completed and swapped: now it counts.
	if err := os.WriteFile(filepath.Join(next, "ANTHROPIC_API_KEY"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	k.swap(filepath.Base(next), map[string]string{"GITHUB_TOKEN": "", "ANTHROPIC_API_KEY": ""})
	c.wait(t, [][]string{{"GITHUB_TOKEN"}})
}

func TestWatchValuesPlainDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "GITHUB_TOKEN"), []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := startWatch(t, dir)
	// Replaced atomically (a new file renamed over the old). os.WriteFile truncates then writes: a tick in between
	// would see an empty value, a real (if brief) change, and report the key twice.
	tmp := filepath.Join(dir, ".GITHUB_TOKEN.tmp")
	if err := os.WriteFile(tmp, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "GITHUB_TOKEN")); err != nil {
		t.Fatal(err)
	}
	c.wait(t, [][]string{{"GITHUB_TOKEN"}})
}

// A reload with a new value: the parsed policy carries it, through the same readValue the server uses.
func TestReloadedValueReachesThePolicy(t *testing.T) {
	k := &kubeletDir{t: t, dir: t.TempDir()}
	k.write(map[string]string{"GITHUB_TOKEN": "ghp_one"})
	read := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(k.dir, filepath.Base(name)))
		return string(b), err
	}
	grants := []byte("secrets:\n  GITHUB_TOKEN: {placeholder: ANGBAND_PH_GITHUB_TOKEN, hosts: [api.github.com], surfaces: [authorization]}\n")
	value := func() string {
		p, err := ParseGrants(grants, read, Sources{})
		if err != nil {
			t.Fatal(err)
		}
		return p.Secrets[0].Value
	}
	if v := value(); v != "ghp_one" {
		t.Fatalf("before: %q", v)
	}
	k.write(map[string]string{"GITHUB_TOKEN": "ghp_two"})
	if v := value(); v != "ghp_two" {
		t.Fatalf("after: %q", v)
	}
}
