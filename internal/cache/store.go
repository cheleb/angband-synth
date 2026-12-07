package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Entry is one cached response: a 200 with its body on disk, or a 404 without one.
type Entry struct {
	Key          string    `json:"key"` // host + escaped path, e.g. repo1.maven.org/maven2/org/…/x.jar
	Status       int       `json:"status"`
	Size         int64     `json:"size"`
	ContentType  string    `json:"contentType,omitempty"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	CachedAt     time.Time `json:"cachedAt"`
	Expires      time.Time `json:"expires,omitzero"` // zero: never
	LastUsed     time.Time `json:"lastUsed"`         // kept in memory, and as the body's (or meta's) mtime on disk
}

func (e *Entry) fresh(now time.Time) bool { return e.Expires.IsZero() || now.Before(e.Expires) }

// Store keeps entries on disk under dir: objects/<h[:2]>/<h> (the body) and <h>.json (the entry; present only once
// the body is complete), where h is the SHA-256 of the key, so no key can name a path of its choosing. tmp/ holds
// downloads in progress. The index is in memory, rebuilt from disk at start, with an LRU list for eviction.
type Store struct {
	dir      string
	maxBytes int64
	onEvict  func(n int)

	mu      sync.Mutex
	entries map[string]*list.Element // of *Entry; front = most recently used
	lru     *list.List
	bytes   int64
}

// OpenStore opens (or creates) a store and indexes what it holds. Leftovers of an interrupted write are removed.
func OpenStore(dir string, maxBytes int64, onEvict func(int)) (*Store, error) {
	s := &Store{dir: dir, maxBytes: maxBytes, onEvict: onEvict, entries: map[string]*list.Element{}, lru: list.New()}
	if err := os.RemoveAll(s.tmpDir()); err != nil {
		return nil, err
	}
	for _, d := range []string{s.tmpDir(), filepath.Join(dir, "objects")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	var found []*Entry
	err := filepath.WalkDir(filepath.Join(dir, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".json") {
			return err
		}
		e, err := readEntry(p)
		if err != nil || s.metaPath(e.Key) != p {
			os.Remove(p) // unreadable, or not where its key says: drop it (its body goes below)
			return nil
		}
		used := p
		if e.Status == 200 {
			used = s.bodyPath(e.Key)
		}
		fi, err := os.Stat(used)
		if err != nil || (e.Status == 200 && fi.Size() != e.Size) {
			os.Remove(p)
			return nil
		}
		e.LastUsed = fi.ModTime()
		found = append(found, e)
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Bodies whose entry is gone.
	_ = filepath.WalkDir(filepath.Join(dir, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".json") {
			if _, err := os.Stat(p + ".json"); err != nil {
				os.Remove(p)
			}
		}
		return nil
	})
	sort.Slice(found, func(i, j int) bool { return found[i].LastUsed.After(found[j].LastUsed) })
	for _, e := range found {
		s.entries[e.Key] = s.lru.PushBack(e)
		s.bytes += e.Size
	}
	s.mu.Lock()
	s.evictLocked()
	s.mu.Unlock()
	return s, nil
}

func readEntry(p string) (*Entry, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var e Entry
	if err := json.Unmarshal(b, &e); err != nil {
		return nil, err
	}
	if e.Key == "" || (e.Status != 200 && e.Status != 404) {
		return nil, fmt.Errorf("not an entry")
	}
	return &e, nil
}

func (s *Store) tmpDir() string { return filepath.Join(s.dir, "tmp") }

func (s *Store) hashPath(key string) string {
	h := sha256.Sum256([]byte(key))
	x := hex.EncodeToString(h[:])
	return filepath.Join(s.dir, "objects", x[:2], x)
}

func (s *Store) bodyPath(key string) string { return s.hashPath(key) }
func (s *Store) metaPath(key string) string { return s.hashPath(key) + ".json" }

// TempFile is where a download goes before Put.
func (s *Store) TempFile() (*os.File, error) { return os.CreateTemp(s.tmpDir(), "dl-") }

// Get returns a copy of the entry and marks it used, or nil.
func (s *Store) Get(key string, now time.Time) *Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.entries[key]
	if !ok {
		return nil
	}
	s.lru.MoveToFront(el)
	e := el.Value.(*Entry)
	e.LastUsed = now
	p := s.metaPath(key)
	if e.Status == 200 {
		p = s.bodyPath(key)
	}
	_ = os.Chtimes(p, now, now) // LastUsed survives a restart
	c := *e
	return &c
}

// Open opens a 200 entry's body. It may fail if the entry was evicted or wiped since Get: a miss then.
func (s *Store) Open(key string) (*os.File, error) { return os.Open(s.bodyPath(key)) }

// Put installs an entry, replacing any for the same key. For a 200, body is the downloaded temp file, moved in.
func (s *Store) Put(e *Entry, body string) error {
	meta, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.hashPath(e.Key)), 0o700); err != nil {
		return err
	}
	mt, err := os.CreateTemp(s.tmpDir(), "meta-")
	if err != nil {
		return err
	}
	_, werr := mt.Write(meta)
	if cerr := mt.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(mt.Name())
		return werr
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// The old entry goes first, so a crash between the renames leaves no entry pointing at the wrong body.
	if el, ok := s.entries[e.Key]; ok {
		s.removeLocked(el, false)
	}
	if e.Status == 200 {
		if err := os.Rename(body, s.bodyPath(e.Key)); err != nil {
			os.Remove(mt.Name())
			return err
		}
	} else {
		os.Remove(s.bodyPath(e.Key))
	}
	if err := os.Rename(mt.Name(), s.metaPath(e.Key)); err != nil {
		os.Remove(mt.Name())
		return err
	}
	c := *e
	s.entries[e.Key] = s.lru.PushFront(&c)
	s.bytes += e.Size
	s.evictLocked()
	return nil
}

// Refresh sets a new expiry on an entry (after an upstream 304).
func (s *Store) Refresh(key string, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.entries[key]
	if !ok {
		return
	}
	e := el.Value.(*Entry)
	e.Expires = expires
	if b, err := json.Marshal(e); err == nil {
		if f, err := os.CreateTemp(s.tmpDir(), "meta-"); err == nil {
			_, werr := f.Write(b)
			if f.Close() == nil && werr == nil {
				_ = os.Rename(f.Name(), s.metaPath(key))
			} else {
				os.Remove(f.Name())
			}
		}
	}
}

// removeLocked drops an entry from the index and the disk (meta first: without it, a body is not an entry).
func (s *Store) removeLocked(el *list.Element, body bool) {
	e := el.Value.(*Entry)
	os.Remove(s.metaPath(e.Key))
	if body {
		os.Remove(s.bodyPath(e.Key))
	}
	s.lru.Remove(el)
	delete(s.entries, e.Key)
	s.bytes -= e.Size
}

func (s *Store) evictLocked() {
	n := 0
	for s.bytes > s.maxBytes && s.lru.Len() > 0 {
		s.removeLocked(s.lru.Back(), true)
		n++
	}
	if n > 0 && s.onEvict != nil {
		s.onEvict(n)
	}
}

// List returns the entries whose key starts with prefix, sorted by key, at most limit (0: all), and whether more
// were left out.
func (s *Store) List(prefix string, limit int) ([]Entry, bool) {
	s.mu.Lock()
	var out []Entry
	for k, el := range s.entries {
		if strings.HasPrefix(k, prefix) {
			out = append(out, *el.Value.(*Entry))
		}
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	if limit > 0 && len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

// Delete removes the entries whose key starts with prefix, and returns how many and their size.
func (s *Store) Delete(prefix string) (n int, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, el := range s.entries {
		if strings.HasPrefix(k, prefix) {
			bytes += el.Value.(*Entry).Size
			s.removeLocked(el, true)
			n++
		}
	}
	return n, bytes
}

// Usage is the store's size on disk and its number of entries.
func (s *Store) Usage() (bytes int64, entries int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bytes, s.lru.Len()
}
