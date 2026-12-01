package main

import (
	"dslauncher/cp0"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every release must say what's new: this fails when the version is bumped without an entry.
func TestChangelogCoversThisVersion(t *testing.T) {
	all := parseChangelog(changelogText)
	if len(all) == 0 || all[0].version != version {
		t.Fatalf("CHANGELOG.md must start with an entry for %s", version)
	}
	for i, r := range all {
		if len(r.items) == 0 || r.date == "" {
			t.Errorf("%s needs a date and at least one change", r.version)
		}
		if i > 0 && !newerVersion(all[i-1].version, r.version) {
			t.Errorf("%s is out of order", r.version)
		}
		for _, it := range r.items {
			if strings.HasSuffix(it, ":") {
				t.Errorf("%s: %q would look like a heading", r.version, it)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join("pkg", "app.conf")); err != nil || !strings.Contains(string(b), "VERSION="+version+"\n") {
		t.Errorf("pkg/app.conf isn't version %s (%v)", version, err)
	}
	if n := strings.Count(changelogText, "\n## "); n != len(all) {
		t.Errorf("%d headings but %d versions read: one is misspelt", n, len(all))
	}
}

func TestParseChangelog(t *testing.T) {
	rs := parseChangelog("# Changelog\r\n\r\n- not a change\r\n## 1.10.0 - 2027-01-02\r\n\r\n- **Bold** and `code`,\r\n  on two lines — “quoted”\r\n- Second:\r\n\r\nA note.\r\n## Unreleased\r\n## v1.9\r\n-\r\n- Only\x1b[31m\r\n")
	got := fmt.Sprintf("%q", rs)
	want := `[{"1.10.0" "2027-01-02" ["Bold and code, on two lines - \"quoted\"" "Second:"]} {"1.9" "" ["Only[31m"]}]`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if rs := parseChangelog("<html>404"); len(rs) != 0 {
		t.Errorf("not a changelog: %v", rs)
	}
	paras := strings.Join(changelogParas(rs, 0), "|")
	if paras != `Version 1.10.0 (Jan 2, 2027):|- Bold and code, on two lines - "quoted"|- Second||Version 1.9:|- Only[31m` {
		t.Errorf("paras: %s", paras)
	}
	if p := changelogParas(rs, 2); p[len(p)-1] != "And 1 older version." {
		t.Errorf("limited: %q", p)
	}
}

func versionsOf(rs []release) string {
	var v []string
	for _, r := range rs {
		v = append(v, r.version)
	}
	return strings.Join(v, " ")
}

func TestUnseenReleases(t *testing.T) {
	one := []string{"x"}
	all := []release{{"99.0.0", "", one}, {version, "", one}, {"0.10.0", "", one}, {"0.9.5", "", nil}, {"0.9.0", "", one}}
	for _, x := range []struct {
		what, seen, prev string
		newInstall       bool
		want             string
	}{
		{"a new install", "", "", true, ""},
		{"from before 0.24.0", "", "0.9.0", false, version + " 0.10.0"},
		{"from before 0.24.0, its source gone", "", "", false, version},
		{"the source kept is a newer one (an undo)", "", "99.0.0", false, version},
		{"several versions skipped", "0.8.0", "0.10.0", false, version + " 0.10.0 0.9.0"},
		{"nothing new", version, "0.10.0", false, ""},
		{"went back from a newer one", "99.0.0", "99.0.0", false, ""},
	} {
		if got := versionsOf(unseenReleases(all, x.seen, x.prev, x.newInstall)); got != x.want {
			t.Errorf("%s: %q, want %q", x.what, got, x.want)
		}
	}
}

// After an update the changes show once, only over the home screen (never over the lock screen).
func TestNewsShowsOnce(t *testing.T) {
	a, _ := touchApp(t, 5)
	a.cfg.SeenVersion = "0.22.0"
	a.newsAtStart()
	if !strings.HasPrefix(versionsOf(a.news), version+" 0.23.0") || strings.Contains(versionsOf(a.news), "0.22.0") {
		t.Fatalf("news: %s", versionsOf(a.news))
	}
	a.push(&Lock{})
	a.checkNews()
	if _, ok := a.top().(*Lock); !ok || loadConfig().SeenVersion == version {
		t.Fatalf("shown over the lock screen: %T", a.top())
	}
	a.pop()
	a.checkNews()
	v, ok := a.top().(*DocText)
	if !ok || loadConfig().SeenVersion != version {
		t.Fatalf("not shown: %T", a.top())
	}
	touchShot(t, a, "news")
	swipe(a, 160, 110, 160, 60, 10, 300e6) // it scrolls under a finger
	if v.top == 0 {
		t.Error("didn't scroll")
	}
	tapKey(a, 4)
	if _, ok := a.top().(*Home); !ok {
		t.Fatalf("OK: %T", a.top())
	}
	a.checkNews()
	a.cfg = loadConfig()
	a.newsAtStart()
	a.checkNews()
	if _, ok := a.top().(*Home); !ok || len(a.news) != 0 {
		t.Error("shown twice")
	}

	// a brand-new install, then the next start
	os.Remove(a.cfg.path)
	a.cfg = loadConfig()
	if !a.cfg.isNew {
		t.Error("should be a new install")
	}
	a.newsAtStart()
	if len(a.news) != 0 || loadConfig().SeenVersion != version || loadConfig().isNew {
		t.Error("a new install has no news")
	}
}

func TestOfferUpdate(t *testing.T) {
	a, _ := touchApp(t, 5)
	installs := 0
	install := func(*App) { installs++ }
	rs := append([]release{
		{"99.1.0", "2027-02-01", []string{"A bigger home screen, with folders for your apps", "Fixes"}},
		{"99.0.0", "2027-01-15", []string{"Something from the version in between"}}}, parseChangelog(changelogText)...)
	offerUpdate(a, "99.1.0", rs, install)
	v, ok := a.top().(*DocText)
	if !ok {
		t.Fatalf("%T", a.top())
	}
	text := strings.Join(v.paras, "\n")
	if !strings.Contains(text, "folders for your apps") || !strings.Contains(text, "in between") || strings.Contains(text, "Version "+version) {
		t.Errorf("page:\n%s", text)
	}
	touchShot(t, a, "offer")
	tap(a, 100, 60)
	tap(a, 100, 60) // a double tap (and Enter) must not install
	v.Key(a, cp0.Key{Name: "ENTER"})
	if installs != 0 || a.top() != View(v) {
		t.Fatal("installed without INSTALL")
	}
	tapKey(a, 8)
	if _, ok := a.top().(*Home); !ok || installs != 0 {
		t.Fatalf("BACK: %T, %d", a.top(), installs)
	}
	offerUpdate(a, "99.1.0", rs, install)
	tapKey(a, 4)
	if _, ok := a.top().(*Home); !ok || installs != 1 {
		t.Fatalf("INSTALL: %T, %d", a.top(), installs)
	}

	// no changelog to be had: it still offers the update
	offerUpdate(a, "99.1.0", nil, install)
	if _, ok := a.top().(*Confirm); !ok {
		t.Fatalf("%T", a.top())
	}
	tapKey(a, 4)
	if installs != 2 {
		t.Error("YES should install")
	}

	showChangelog(a)
	touchShot(t, a, "whats-new")
	if p := a.top().(*DocText).paras; !strings.Contains(p[len(p)-1], "update itself") {
		t.Errorf("should reach the oldest version: %q", p[len(p)-1])
	}
	a.pop()
	a.push(updatesPage(a))
	touchShot(t, a, "updates-page")
}
