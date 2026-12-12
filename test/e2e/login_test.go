//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cheleb/angband-synth/internal/apiclient"
)

// angband login (plans/phase-8-api-and-web.md, step 4a): T121. The CLI runs GitHub's device flow through the API;
// the person approves the code it prints; its login then carries every user command.

var codeRE = regexp.MustCompile(`enter the code (\S+)`)

// cliLogin runs angband login as who, approving the code it prints as that GitHub account (the fake's door).
func cliLogin(t *testing.T, c *apiConn, who, loginFile string) cliResult {
	t.Helper()
	return cliDevice(t, c, "login", who, loginFile)
}

// cliDevice runs angband login or signup, the device flow's two commands.
func cliDevice(t *testing.T, c *apiConn, command, who, loginFile string) cliResult {
	t.Helper()
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, []byte(c.ca), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(bg(t), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, angbandBin(t), command, "--api", "https://"+apiName, "--ca", ca, "--address", c.fwd.addr)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+filepath.Join(t.TempDir(), "none"), apiclient.LoginEnv+"="+loginFile)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		line := sc.Text()
		errb.WriteString(line + "\n")
		if m := codeRE.FindStringSubmatch(line); m != nil {
			approve(t, who, m[1])
		}
	}
	err = cmd.Wait()
	r := cliResult{stdout: out.String(), stderr: errb.String()}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCLILogin(t *testing.T) {
	c := apiConnect(t)
	_, _ = chartUser(t, "e2e-alice", aliceID)
	login := filepath.Join(t.TempDir(), "login.json")

	t.Run("T121a angband login: GitHub's device flow, then every user command through the API", func(t *testing.T) {
		r := cliLogin(t, c, "e2e-alice", login)
		if r.code != 0 || !strings.Contains(r.stdout, "logged in to https://"+apiName+" as e2e-alice") {
			t.Fatalf("login: %s", r)
		}
		st, err := os.Stat(login)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("the login file: %v %v", err, st)
		}
		// No kubeconfig at all: the API is the only way there is.
		alice := user{name: "e2e-alice", kubeconfig: filepath.Join(t.TempDir(), "none"), login: login}
		if r := alice.run(t, "", "status"); r.code != 0 || !strings.HasPrefix(r.stdout, "AGENT") {
			t.Errorf("status through the API: %s", r)
		}
		if r := alice.run(t, "", "runs"); r.code != 0 || !strings.HasPrefix(r.stdout, "RUN") {
			t.Errorf("runs through the API: %s", r)
		}
		if r := alice.run(t, "", "logout"); r.code != 0 || !strings.Contains(r.stdout, "logged out of https://"+apiName) {
			t.Errorf("logout: %s", r)
		}
		if r := alice.run(t, "", "status"); r.code != 1 || !strings.Contains(r.stderr, "not logged in: angband login") {
			t.Errorf("after logout, want a refusal pointing at angband login, not the kubeconfig: %s", r)
		}
	})

	t.Run("T121b a GitHub account that isn't a user: no login saved", func(t *testing.T) {
		dan := filepath.Join(t.TempDir(), "dan.json")
		r := cliLogin(t, c, "e2e-dan", dan)
		if r.code == 0 || !strings.Contains(r.stderr, "is not an Angband user") {
			t.Errorf("e2e-dan's login: %s", r)
		}
		if _, err := os.Stat(dan); !os.IsNotExist(err) {
			t.Errorf("a login saved for someone who isn't a user: %v", err)
		}
	})
}
