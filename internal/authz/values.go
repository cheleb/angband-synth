package authz

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The kubelet mounts a Secret as a directory of links: <key> → ..data/<key>, where ..data links to a timestamped
// directory. An update writes a whole new timestamped directory, then swaps ..data in one rename. So ..data changing
// target means "a new, complete set of values"; the files are read only through that target, never half-written.
const kubeletDataLink = "..data"

// valueSet is the content hash of each value file.
type valueSet map[string][32]byte

// readValueSet hashes the value files in dir: through ..data when it exists (a kubelet mount), else the regular
// files (tests, local runs). The returned version is ..data's target, or "" without one.
func readValueSet(dir string) (string, valueSet, error) {
	version, err := os.Readlink(filepath.Join(dir, kubeletDataLink))
	base := dir
	if err == nil {
		if !filepath.IsAbs(version) {
			base = filepath.Join(dir, version)
		} else {
			base = version
		}
	} else {
		version = ""
	}
	set := valueSet{}
	if err := hashDir(base, "", set); err != nil {
		return "", nil, err
	}
	return version, set, nil
}

// hashDir adds the files under base/rel to set, keyed by their path (users/<id>/<NAME> for a personal value).
// Names starting with "." are the kubelet's own, never values.
func hashDir(base, rel string, set valueSet) error {
	entries, err := os.ReadDir(filepath.Join(base, rel))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		key := path.Join(rel, e.Name())
		if e.IsDir() {
			if err := hashDir(base, key, set); err != nil {
				return err
			}
			continue
		}
		b, err := os.ReadFile(filepath.Join(base, key))
		if err != nil {
			return err
		}
		set[key] = sha256.Sum256(b)
	}
	return nil
}

// changedKeys lists the keys added, removed or changed between two sets, sorted.
func changedKeys(old, cur valueSet) []string {
	var out []string
	for k, h := range cur {
		if o, ok := old[k]; !ok || o != h {
			out = append(out, k)
		}
	}
	for k := range old {
		if _, ok := cur[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// WatchValues polls dir every interval and calls onChange with the names of the keys whose content changed (never
// the values). A kubelet mount is re-read only when ..data points somewhere new. It returns when ctx is done.
func WatchValues(ctx context.Context, dir string, interval time.Duration, log *slog.Logger, onChange func(changed []string)) {
	version, set, err := readValueSet(dir)
	if err != nil {
		log.Warn("secret values unreadable; watching for them", "dir", dir, "err", err)
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if version != "" {
			if v, err := os.Readlink(filepath.Join(dir, kubeletDataLink)); err == nil && v == version {
				continue // the cheap check: nothing swapped
			}
		}
		v, cur, err := readValueSet(dir)
		if err != nil {
			log.Warn("secret values unreadable", "dir", dir, "err", err)
			continue
		}
		changed := changedKeys(set, cur)
		version, set = v, cur
		if len(changed) > 0 {
			onChange(changed)
		}
	}
}

// usersDir holds the personal secrets' values: users/<id>/<NAME>, one projected Secret per user and secret
// (plans/phase-7g-users.md, decision 5).
const usersDir = "users"

// readUserValues reads a personal secret's value of each user who has one. A directory that isn't a user id is
// skipped; an unreadable value is logged, and that user has none.
func readUserValues(dir, name string, log *slog.Logger) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(dir, usersDir))
	if err != nil {
		return out // no user has any value
	}
	for _, e := range entries {
		id := e.Name()
		if !UserID.MatchString(id) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, usersDir, id, filepath.Base(name)))
		if err != nil {
			if !os.IsNotExist(err) {
				log.Warn("personal value unreadable", "secret", name, "user", id, "err", err)
			}
			continue
		}
		out[id] = string(b)
	}
	return out
}
