package controller

import (
	"context"
	"net/http"
	"testing"

	"github.com/cheleb/angband-synth/internal/fakeupstream"
)

// Who may declare a repository (angband-api asks): only one the token reaches, spelled as GitHub does; an account by
// its number, whatever its permission elsewhere.
func TestWhoMayDeclare(t *testing.T) {
	gh := fakeupstream.New(fakeupstream.Config{Owner: "cheleb", Repos: []string{"one", "two", "Beyond"}, Users: map[string]fakeupstream.User{
		"t1": {Login: "bob", ID: 7, Permission: "write", AdminOf: []string{"two"}}, "t2": {Login: "carol", ID: 8}}})
	ctx := context.Background()
	c := &GitHub{BaseURL: "https://api.github.com", HTTP: &http.Client{Transport: handlerTransport{gh}}, Token: gh.InstallationToken([]string{"one", "two"}, map[string]string{"metadata": "read"})}
	for name, want := range map[string]string{"Cheleb/TWO": "cheleb/two", "cheleb/Beyond": "", "someone/two": "", "cheleb/nowhere": ""} {
		if got, ok, err := c.Installed(ctx, name); err != nil || got != want || ok != (want != "") {
			t.Errorf("%s: %q %v %v, want %q", name, got, ok, err, want)
		}
	}
	for _, x := range []struct {
		repo string
		id   int64
		want string
	}{{"two", 7, "admin"}, {"one", 7, "write"}, {"two", 8, "none"}, {"two", 1, "admin"}} {
		if got, err := c.PermissionOf(ctx, "cheleb", x.repo, x.id); err != nil || got != x.want {
			t.Errorf("%d on %s: %q %v, want %s", x.id, x.repo, got, err, x.want)
		}
	}
	if p, err := c.PermissionOf(ctx, "cheleb", "two", 99); err == nil {
		t.Errorf("no such account: %q", p)
	}
}
