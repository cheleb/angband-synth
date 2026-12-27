package controller

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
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

// An organization's repositories are whole or an error, page after page (GitHub gives 100 at most), without the archived
// ones and another owner's; a repository on the last page is found too.
func TestReached(t *testing.T) {
	ctx := context.Background()
	pages, failing := []int{}, 0
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var page int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		pages = append(pages, page)
		if r.URL.Path != "/installation/repositories" || r.URL.Query().Get("per_page") != "100" || page == failing {
			http.Error(w, `{"message":"no"}`, http.StatusBadGateway)
			return
		}
		var l []string
		for i := (page - 1) * 100; i < min(page*100, 203); i++ {
			owner := "Org"
			if i == 1 {
				owner = "Org-other"
			}
			l = append(l, fmt.Sprintf(`{"full_name":"%s/r%d","archived":%v,"private":%v}`, owner, i, i == 150, i%2 == 0))
		}
		_, _ = fmt.Fprintf(w, `{"total_count":203,"repositories":[%s]}`, strings.Join(l, ","))
	})
	c := &GitHub{BaseURL: "https://api.github.com", HTTP: &http.Client{Transport: handlerTransport{h}}}
	got, err := c.Reached(ctx, "org")
	if err != nil || len(got) != 201 || slices.Contains(got, "Org/r150") || slices.Contains(got, "Org-other/r1") || got[200] != "Org/r202" || !slices.Equal(pages, []int{1, 2, 3}) {
		t.Errorf("%d of them, pages %v: %v", len(got), pages, err)
	}
	if name, ok, err := c.Installed(ctx, "org/R202"); name != "Org/r202" || !ok || err != nil {
		t.Errorf("on the last page: %q %v %v", name, ok, err)
	}
	pages = nil
	if _, ok, err := c.Installed(ctx, "org/r3"); !ok || err != nil || len(pages) != 1 {
		t.Errorf("on the first page: %v %v, pages %v", ok, err, pages)
	}
	failing = 2
	if got, err := c.Reached(ctx, "org"); err == nil || got != nil {
		t.Errorf("a page fails: %d of them, %v", len(got), err)
	}
}
