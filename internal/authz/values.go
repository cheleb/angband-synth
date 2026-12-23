package authz

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"os"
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
	entries, err := os.ReadDir(base)
	if err != nil {
		return "", nil, err
	}
	set := valueSet{}
	for _, e := range entries {
		// Names starting with "." are the kubelet's own, never values.
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(base, e.Name()))
		if err != nil {
			return "", nil, err
		}
		set[e.Name()] = sha256.Sum256(b)
	}
	return version, set, nil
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
