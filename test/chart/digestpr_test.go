package chart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The digest PR (scripts/image-digests.sh), run for real against a repository of its own. gh and docker are stand-ins:
// gh says whether a PR is open, docker which commit an image was built from.

const ghStub = `#!/bin/sh
echo "$@" | head -1 >> "$STUB/gh.log"
case "$1 $2" in
  "pr list") [ ! -e "$STUB/gh-down" ] || exit 1; cat "$STUB/pr" 2>/dev/null ;;
esac
exit 0
`

const dockerStub = `#!/bin/sh
d=${4##*@sha256:}
[ -e "$STUB/rev-$d" ] && printf '{"config":{"Labels":{"org.opencontainers.image.revision":"%s"}}}' "$(cat "$STUB/rev-$d")"
exit 0
`

type digestRepo struct {
	t                    *testing.T
	script, origin, work string
	stub                 string
}

func digest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

func values(authz, api, web string) string {
	return fmt.Sprintf("authz:\n  image: {digest: %s}   # pinned\napi:\n  image: {digest: %s}\nweb:\n  image: {digest: %s}\n", authz, api, web)
}

func newDigestRepo(t *testing.T) *digestRepo {
	t.Helper()
	for _, p := range []string{"bash", "git", "yq", "jq", "perl"} {
		if _, err := exec.LookPath(p); err != nil {
			if os.Getenv("CI") != "" {
				t.Fatalf("needs %s", p)
			}
			t.Skipf("needs %s", p)
		}
	}
	script, err := filepath.Abs("../../scripts/image-digests.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := &digestRepo{t: t, script: script, origin: filepath.Join(dir, "origin"), work: filepath.Join(dir, "work"), stub: filepath.Join(dir, "stub")}
	for name, body := range map[string]string{"gh": ghStub, "docker": dockerStub} {
		r.write(filepath.Join(r.stub, name), body)
		if err := os.Chmod(filepath.Join(r.stub, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.run(dir, "git", "init", "-q", "--bare", "-b", "master", r.origin)
	r.run(dir, "git", "clone", "-q", r.origin, r.work)
	r.run(r.work, "git", "checkout", "-q", "-B", "master")
	r.run(r.work, "git", "commit", "-q", "--allow-empty", "-m", "empty")
	r.merge(values(digest("a"), digest("b"), digest("c")))
	return r
}

func (r *digestRepo) write(path, body string) {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *digestRepo) try(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+r.stub+":"+os.Getenv("PATH"), "STUB="+r.stub,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid", "GITHUB_REPOSITORY=o/r", "GITHUB_RUN_ID=")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *digestRepo) run(dir, name string, args ...string) string {
	r.t.Helper()
	out, err := r.try(dir, name, args...)
	if err != nil {
		r.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(out)
}

// merge commits the values file to master, and returns the commit.
func (r *digestRepo) merge(v string) string {
	r.t.Helper()
	r.run(r.work, "git", "checkout", "-q", "master")
	r.write(filepath.Join(r.work, "deploy/values/env.yaml"), v)
	r.run(r.work, "git", "add", "-A")
	r.run(r.work, "git", "commit", "-q", "--allow-empty", "-m", "a change")
	r.run(r.work, "git", "push", "-q", "origin", "master")
	return r.run(r.work, "git", "rev-parse", "HEAD")
}

// publish runs the script as the digests job does, on master, and returns the values file the PR's branch then has.
func (r *digestRepo) publish(args ...string) string {
	r.t.Helper()
	r.run(r.work, "git", "checkout", "-q", "master")
	out := r.run(r.work, "bash", append([]string{r.script}, args...)...)
	r.t.Log(out)
	r.write(filepath.Join(r.stub, "pr"), "7\n")
	return r.run(r.origin, "git", "show", "bot/image-digests:deploy/values/env.yaml") + "\n"
}

func (r *digestRepo) builtFrom(d, commit string) {
	r.write(filepath.Join(r.stub, "rev-"+strings.TrimPrefix(d, "sha256:")), commit)
}

func expectValues(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("the PR's values:\n%s\nwant:\n%s", got, want)
	}
}

func TestDigestPRKeepsWhatWaits(t *testing.T) {
	r := newDigestRepo(t)
	a, b, c := digest("a"), digest("b"), digest("c")
	expectValues(t, r.publish("authz="+digest("1")), values(digest("1"), b, c))
	r.merge(values(a, b, c))
	expectValues(t, r.publish("web="+digest("2")), values(digest("1"), b, digest("2")))
	// A newer build of an image that waits replaces it.
	expectValues(t, r.publish("authz="+digest("3")), values(digest("3"), b, digest("2")))
	log, _ := os.ReadFile(filepath.Join(r.stub, "gh.log"))
	if n := strings.Count(string(log), "pr create"); n != 1 {
		t.Errorf("%d PRs created, want 1:\n%s", n, log)
	}
}

func TestDigestPRMasterWins(t *testing.T) {
	r := newDigestRepo(t)
	b, c := digest("b"), digest("c")
	r.publish("authz=" + digest("1"))
	// master pinned another authz since: the waiting one is dropped.
	r.merge(values(digest("9"), b, c))
	expectValues(t, r.publish("web="+digest("2")), values(digest("9"), b, digest("2")))
}

func TestDigestPRForgetsAClosedPR(t *testing.T) {
	r := newDigestRepo(t)
	r.publish("authz=" + digest("1"))
	r.write(filepath.Join(r.stub, "pr"), "")
	expectValues(t, r.publish("web="+digest("2")), values(digest("a"), digest("b"), digest("2")))
}

func TestDigestPRLeavesOutAnOlderImage(t *testing.T) {
	r := newDigestRepo(t)
	a, b, c := digest("a"), digest("b"), digest("c")
	first := r.run(r.work, "git", "rev-parse", "HEAD")
	second := r.merge(values(a, b, c))
	r.builtFrom(a, second)
	r.builtFrom(digest("1"), first)
	expectValues(t, r.publish("authz="+digest("1"), "web="+digest("2")), values(a, b, digest("2")))
}

func TestDigestPRStopsWhenThePRsCantBeListed(t *testing.T) {
	r := newDigestRepo(t)
	r.publish("authz=" + digest("1"))
	before := r.run(r.origin, "git", "rev-parse", "bot/image-digests")
	r.write(filepath.Join(r.stub, "gh-down"), "")
	r.run(r.work, "git", "checkout", "-q", "master")
	if out, err := r.try(r.work, "bash", r.script, "web="+digest("2")); err == nil {
		t.Errorf("the script went on:\n%s", out)
	}
	if after := r.run(r.origin, "git", "rev-parse", "bot/image-digests"); after != before {
		t.Error("the branch was rebuilt without knowing what it held")
	}
}
