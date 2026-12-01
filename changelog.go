package main

// What's new: CHANGELOG.md, shown on the Cardputer. Before an update Duo reads the new version's
// copy from GitHub and lists everything since the version that's installed. After an update it
// shows its own copy (built in) once, when the home screen is in front. Settings > Updates >
// What's new shows all of it.
//
// The file: "## 0.24.0 - 2026-11-30" starts a version, "- text" is a change (it may go on over
// indented lines). Anything before the first version is for people reading the file. Every
// release needs an entry (TestChangelogCoversThisVersion).

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

//go:embed CHANGELOG.md
var changelogText string

type release struct {
	version string
	date    string // 2026-11-30, or ""
	items   []string
}

var (
	releaseRe = regexp.MustCompile(`^##\s+v?([0-9]+(?:\.[0-9]+)*)(?:\s+-\s+([0-9]{4}-[0-9]{2}-[0-9]{2}))?\s*$`)
	mdMarks   = strings.NewReplacer("**", "", "`", "")
)

const (
	changelogMax   = 256 << 10 // bytes read from GitHub
	changelogItems = 60        // changes shown before an update
)

// parseChangelog reads the versions in the order they're written. Text is kept to what Duo's
// font can draw.
func parseChangelog(text string) []release {
	var out []release
	inItem := false
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			inItem = false
			if m := releaseRe.FindStringSubmatch(line); m != nil {
				out = append(out, release{version: m[1], date: m[2]})
			}
			continue
		}
		if len(out) == 0 {
			continue
		}
		r := &out[len(out)-1]
		item, isItem := strings.CutPrefix(line, "- ")
		rest := musicASCII(mdMarks.Replace(line))
		switch {
		case isItem:
			item = musicASCII(mdMarks.Replace(item))
			inItem = item != ""
			if inItem {
				r.items = append(r.items, item)
			}
		case rest == "":
			inItem = false
		case inItem && (line[0] == ' ' || line[0] == '\t'):
			r.items[len(r.items)-1] += " " + rest
		}
	}
	return out
}

// releasesBetween are the versions after `after` up to `upTo`, newest first.
func releasesBetween(all []release, after, upTo string) []release {
	var out []release
	for _, r := range all {
		if len(r.items) > 0 && newerVersion(r.version, after) && !newerVersion(r.version, upTo) {
			out = append(out, r)
		}
	}
	return out
}

// changelogParas lays versions out for a DocText, at most limit changes (0: all of them).
func changelogParas(rs []release, limit int) []string {
	var paras []string
	n := 0
	for i, r := range rs {
		if limit > 0 && n+len(r.items) > limit && n > 0 {
			return append(paras, "", "And "+count(len(rs)-i, "older version", "older versions")+".")
		}
		if i > 0 {
			paras = append(paras, "")
		}
		head := "Version " + r.version
		if t, err := time.Parse("2006-01-02", r.date); err == nil {
			head += " (" + t.Format("Jan 2, 2006") + ")"
		}
		paras = append(paras, head+":")
		for _, it := range r.items {
			// a line ending in ":" is drawn as a heading
			paras = append(paras, "- "+strings.TrimRight(it, ":"))
		}
		n += len(r.items)
	}
	return paras
}

// fetchChangelog reads the changelog of the version the last check found (latestVersion).
func fetchChangelog() ([]release, error) {
	updateRefMu.Lock()
	ref := updateRef
	updateRefMu.Unlock()
	mainGo, _ := updateURLs(ref)
	url := strings.TrimSuffix(mainGo, "main.go") + "CHANGELOG.md"
	out, err := run(15*time.Second, "curl", "-fsSL", "--max-time", "12", "--max-filesize", itoa(changelogMax), url)
	if err != nil {
		return nil, err
	}
	if len(out) > changelogMax {
		return nil, errors.New("the changelog is too big")
	}
	return parseChangelog(out), nil
}

// offerUpdate shows what's new in version latest, with INSTALL. rs is its changelog; without
// one (GitHub couldn't be reached for it) it just asks.
func offerUpdate(a *App, latest string, rs []release, install func(a *App)) {
	between := releasesBetween(rs, version, latest)
	if len(between) == 0 {
		confirm(a, "UPDATE?", "Install Duo Launcher "+latest+" (you have "+version+
			")? It downloads and builds on the device, which takes a few minutes, then restarts.", func() { install(a) })
		return
	}
	paras := []string{"You have " + version + ". Installing takes a few minutes, then Duo restarts. Press 4 to install.", ""}
	a.snd.Play("modal")
	a.push(&DocText{title: "UPDATE TO " + latest, art: artRefresh, paras: append(paras, changelogParas(between, changelogItems)...),
		act: "INSTALL", keyOnly: true, do: install})
}

// showChangelog is Settings > Updates > What's new.
func showChangelog(a *App) {
	a.push(&DocText{title: "WHAT'S NEW", art: artRefresh, paras: changelogParas(parseChangelog(changelogText), 0)})
}

// ---- after an update ----

// previousVersion is the version the last update replaced, from the source kept with it ("" if
// there is none).
func previousVersion() string {
	b, err := os.ReadFile(filepath.Join(appDir, "src.prev", "main.go"))
	if err != nil {
		return ""
	}
	if m := versionRe.FindStringSubmatch(string(b)); m != nil {
		return m[1]
	}
	return ""
}

// unseenReleases are the versions to show after starting. seen is the version whose changes
// were last shown: "" before 0.24.0, when prev (the version the update replaced) says where to
// start, and without it only this version is shown. A new install has nothing to catch up on.
func unseenReleases(all []release, seen, prev string, newInstall bool) []release {
	switch {
	case seen == "" && newInstall:
		return nil
	case seen == "" && prev != "" && newerVersion(version, prev):
		return releasesBetween(all, prev, version)
	case seen == "":
		for _, r := range all {
			if r.version == version && len(r.items) > 0 {
				return []release{r}
			}
		}
		return nil
	}
	return releasesBetween(all, seen, version) // (none after going back to an older version)
}

// newsAtStart works out what there is to show; checkNews shows it.
func (a *App) newsAtStart() {
	if a.cfg.SeenVersion == version {
		return
	}
	a.news = unseenReleases(parseChangelog(changelogText), a.cfg.SeenVersion, previousVersion(), a.cfg.isNew)
	if len(a.news) == 0 {
		a.cfg.SeenVersion = version
		a.save()
	}
}

// checkNews shows what's new once the home screen is in front (so after the PIN). It only
// counts as seen then.
func (a *App) checkNews() {
	if len(a.news) == 0 || a.dimLevel != 0 || a.launch != nil || a.busy() != "" || a.touch.on {
		return
	}
	if _, home := a.top().(*Home); !home {
		return
	}
	rs := a.news
	a.news = nil
	a.cfg.SeenVersion = version
	a.save()
	a.snd.Play("notice")
	a.push(&DocText{title: "WHAT'S NEW IN " + version, art: artRefresh, paras: changelogParas(rs, 0),
		act: "OK", do: func(a *App) {}})
}
