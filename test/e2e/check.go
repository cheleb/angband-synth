// Package e2e holds Angband's end-to-end tests (phase 5). The tests themselves need a cluster and the build tag
// e2e (make e2e, make e2e-real); this file holds the checks they share that need no cluster, unit-tested on every
// run. They encode docs/guide/08-testing.md: a deny is a deny only if angband-authz says so, evidence must not be
// empty, logs are parsed as JSON, and the leak detector refuses to run blind.
package e2e

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// DenyPrefix starts the body of every response angband-authz denies. A 403 without it came from the upstream
// (a rate limit, a permission), not from Angband (rule 6).
const DenyPrefix = "angband-authz: "

// DenyReason returns angband-authz's reason from a response body, or ok=false if the body isn't one of its denials.
func DenyReason(body string) (reason string, ok bool) {
	r, ok := strings.CutPrefix(body, DenyPrefix)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(r), true
}

// LogLine is one JSON log record.
type LogLine map[string]any

// Str returns a field as a string ("" if absent or not a string).
func (l LogLine) Str(k string) string { s, _ := l[k].(string); return s }

// ParseLogs decodes JSON lines; lines that aren't JSON objects (a panic's stack, Envoy's text log) are skipped.
func ParseLogs(raw string) []LogLine {
	var out []LogLine
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 || b[0] != '{' {
			continue
		}
		var l LogLine
		if json.Unmarshal(b, &l) == nil {
			out = append(out, l)
		}
	}
	return out
}

// Evidence fails on an empty or blank capture: a negative check compared against nothing passes for the wrong
// reason (rule 4). It returns the trimmed capture.
func Evidence(what, s string) (string, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return "", fmt.Errorf("%s: empty capture: nothing was checked", what)
	}
	return t, nil
}

// Detector finds secret values in text. Its patterns come from local files only (the values never go on a
// command line or into a pod): each raw value, and the Basic encoding git and gh send ("x-access-token:<v>").
// PEM keys are matched by their base64 lines.
type Detector struct {
	patterns [][]byte
	names    []string
}

// NewDetector reads the values. Missing files are skipped (that secret isn't loaded); an empty pattern is an
// error, because it would match every line (rule 2).
func NewDetector(files map[string]string) (*Detector, error) {
	d := &Detector{}
	for name, path := range files {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if bytes.Contains(b, []byte("-----BEGIN")) {
			for _, line := range bytes.Split(b, []byte("\n")) {
				line = bytes.TrimSpace(line)
				if len(line) >= 40 && !bytes.HasPrefix(line, []byte("-----")) {
					d.add(name, line)
				}
			}
			continue
		}
		if err := d.AddValue(name, b); err != nil {
			return nil, fmt.Errorf("%w (%s)", err, path)
		}
	}
	if len(d.patterns) == 0 {
		return nil, errors.New("leak detector: no secret file found: it would find nothing")
	}
	return d, nil
}

// AddValue adds a secret value, and the forms it is sent in (Basic, base64).
func (d *Detector) AddValue(name string, b []byte) error {
	v := bytes.TrimSpace(b)
	if len(v) == 0 {
		return fmt.Errorf("leak detector: %s is empty: refusing a pattern that matches everything", name)
	}
	d.add(name, v)
	d.add(name+" (Basic)", []byte(base64.StdEncoding.EncodeToString(append([]byte("x-access-token:"), v...))))
	d.add(name+" (base64)", []byte(base64.StdEncoding.EncodeToString(v))) // an injected user:password, as sent
	return nil
}

func (d *Detector) add(name string, p []byte) {
	d.patterns = append(d.patterns, bytes.Clone(p))
	d.names = append(d.names, name)
}

// Redact replaces every secret value in s with [REDACTED:<name>]: test output must never carry a value, even
// when the test is failing because a value leaked.
func (d *Detector) Redact(s string) string {
	for i, p := range d.patterns {
		s = strings.ReplaceAll(s, string(p), "[REDACTED:"+d.names[i]+"]")
	}
	return s
}

// Count returns how many lines of s contain any secret, and which secrets (by name, never the value).
func (d *Detector) Count(s string) (lines int, which []string) {
	seen := map[string]bool{}
	for _, line := range strings.Split(s, "\n") {
		hit := false
		for i, p := range d.patterns {
			if strings.Contains(line, string(p)) {
				hit = true
				if !seen[d.names[i]] {
					seen[d.names[i]] = true
					which = append(which, d.names[i])
				}
			}
		}
		if hit {
			lines++
		}
	}
	return lines, which
}
