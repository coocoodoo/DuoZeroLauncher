package main

// Music's Library screen: Artists, Albums, Songs, Genres, Years, Decades, Composers, Favourites,
// Recently played, Most played, Recently added, search, and the folders. Each level is a page.
// RIGHT goes into rows with an arrow at their end, and LEFT (or Esc, Backspace) goes back: the
// title bar of every page but the first has a key with a left arrow and where it goes
// (backTitle). Enter opens a group or plays a song (with the rest of its list as the queue), A
// plays all of what is chosen, L marks a favourite, G sets the genre, / searches.

import (
	"dslauncher/cp0"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type libRow struct {
	label, sub string
	art        []string
	open       func(a *App)
	song       *musicSong   // a song (open is nil)
	songs      []*musicSong // what A plays and G sets the genre of
	more       bool         // opens a page: an arrow at its end, and RIGHT opens it
	keycap     string       // the key that does the same, at its end
}

type libPage struct {
	title    string
	empty    string
	build    func(a *App, songs []*musicSong) []libRow
	rows     []libRow
	sel, top int
	rev      int
	stale    bool
	shown    time.Time // when it was opened (the back arrow moves for a moment)
}

type MusicLib struct {
	pages   []*libPage
	backEnd int // where the back key ends (0: no back key)
}

func (v *MusicLib) page() *libPage { return v.pages[len(v.pages)-1] }

// openLibrary shows the library where it was left, and brings it up to date.
func openLibrary(a *App) {
	p := a.musicPlayer()
	if a.musicLib == nil {
		a.musicLib = &MusicLib{}
		a.musicLib.push(a, libRoot(a.musicLib))
	}
	a.musicLib.page().stale = true // play counts may have moved
	p.lib.scan(p.libraryDir())
	a.replace(a.musicLib)
}

func (v *MusicLib) push(a *App, p *libPage) {
	v.pages = append(v.pages, p)
	p.rev, p.shown = -1, time.Now()
	if len(v.pages) > 1 { // (the first page comes with the screen)
		a.slide(1, 0)
	}
	v.refresh(a)
}

func (v *MusicLib) back(a *App) bool {
	if len(v.pages) < 2 {
		return false
	}
	v.pages = v.pages[:len(v.pages)-1]
	v.page().stale = true
	a.slide(-1, 0)
	a.snd.Play("back")
	return true
}

// refresh builds the page's rows again when the library changed, keeping the chosen row.
func (v *MusicLib) refresh(a *App) {
	p := v.page()
	songs, rev, _, _, _ := a.musicPlayer().lib.all()
	if p.rev == rev && !p.stale {
		return
	}
	first := p.rev < 0
	was := libRow{}
	if p.sel < len(p.rows) {
		was = p.rows[p.sel]
	}
	p.rows = p.build(a, songs)
	p.rev, p.stale = rev, false
	if !first {
		for i, r := range p.rows {
			if r.label == was.label && (was.song == nil) == (r.song == nil) && (was.song == nil || was.song.Path == r.song.Path) {
				p.sel = i
				break
			}
		}
	}
	p.sel = max(0, min(p.sel, len(p.rows)-1))
}

var libKinds = []struct {
	name, one, many string
	kind            int
}{
	{"Artists", "artist", "artists", libArtists}, {"Albums", "album", "albums", libAlbums}, {"Songs", "", "", -1},
	{"Genres", "genre", "genres", libGenres}, {"Years", "year", "years", libYears},
	{"Decades", "decade", "decades", libDecades}, {"Composers", "composer", "composers", libComposers},
}

var libSmart = []struct {
	name, empty string
	kind        int
}{
	{"Favourites", "No favourites yet (press L on a song)", smartFavourites},
	{"Recently played", "Nothing played yet", smartRecent},
	{"Most played", "Nothing played yet", smartMost},
	{"Recently added", "No songs", smartAdded},
}

// libRoot is the first page.
func libRoot(v *MusicLib) *libPage {
	return &libPage{title: "Library", build: func(a *App, songs []*musicSong) []libRow {
		var rows []libRow
		for _, k := range libKinds {
			k := k
			if k.kind < 0 {
				rows = append(rows, libRow{label: k.name, sub: itoa(len(songs)), art: artMusic, songs: songs, more: true, open: func(a *App) {
					v.push(a, songsPage(k.name, "No songs in the music folder", func(a *App, s []*musicSong) []*musicSong {
						s = append([]*musicSong(nil), s...)
						sortByName(s)
						return s
					}))
				}})
				continue
			}
			rows = append(rows, libRow{label: k.name, sub: itoa(knownGroups(groupSongs(songs, k.kind))), art: artQueue, more: true,
				open: func(a *App) { v.push(a, groupsPage(v, k.name, k.kind, nil)) }})
		}
		stats := a.musicPlayer().lib.allStats()
		for _, s := range libSmart {
			s := s
			list := smartSongs(songs, stats, s.kind)
			rows = append(rows, libRow{label: s.name, sub: itoa(len(list)), art: artStar, songs: list, more: true, open: func(a *App) {
				v.push(a, songsPage(s.name, s.empty, func(a *App, all []*musicSong) []*musicSong {
					return smartSongs(all, a.musicPlayer().lib.allStats(), s.kind)
				}))
			}})
		}
		return append(rows,
			libRow{label: "Search", keycap: "/", art: artZoom, open: v.search},
			libRow{label: "Folders", art: artFolder, more: true, open: func(a *App) { a.replace(newMusicFiles(a, a.musicPlayer().musicDir())) }},
			libRow{label: "Music folder", sub: musicASCII(tilde(a.musicPlayer().libraryDir())), art: artFolder, more: true,
				open: func(a *App) { pickMusicDir(a, a.musicPlayer().libraryDir(), nil) }})
	}}
}

func knownGroups(g []*musicGroup) int {
	if n := len(g); n > 0 && g[n-1].Unknown {
		return n - 1
	}
	return len(g)
}

func songCount(n int) string {
	if n == 1 {
		return "1 song"
	}
	return fmt.Sprintf("%d songs", n)
}

// inGroup finds a group's songs again (the library may have changed since it was listed).
func inGroup(kind int, name, sub string, from func([]*musicSong) []*musicSong) func([]*musicSong) []*musicSong {
	return func(songs []*musicSong) []*musicSong {
		if from != nil {
			songs = from(songs)
		}
		for _, g := range groupSongs(songs, kind) {
			if g.Name == name && g.Sub == sub {
				return g.Songs
			}
		}
		return nil
	}
}

// groupsPage lists the groups of one kind (among the songs from picks out; nil: all of them).
func groupsPage(v *MusicLib, title string, kind int, from func([]*musicSong) []*musicSong) *libPage {
	return &libPage{title: title, empty: "No songs in the music folder", build: func(a *App, songs []*musicSong) []libRow {
		if from != nil {
			songs = from(songs)
		}
		var rows []libRow
		for _, g := range groupSongs(songs, kind) {
			g := g
			sub := songCount(len(g.Songs))
			if kind == libAlbums && g.Sub != "" {
				sub = g.Sub
			}
			pick := inGroup(kind, g.Name, g.Sub, from)
			rows = append(rows, libRow{label: g.Name, sub: sub, art: artQueue, songs: g.Songs, more: true, open: func(a *App) {
				if kind == libGenres {
					v.push(a, genrePage(v, g.Name, pick))
					return
				}
				if kind == libArtists {
					if albums := groupSongs(g.Songs, libAlbums); len(albums) > 1 {
						v.push(a, artistPage(v, g.Name, pick))
						return
					}
				}
				v.push(a, songsPage(g.Name, "No songs", func(a *App, s []*musicSong) []*musicSong { return pick(s) }))
			}})
		}
		return rows
	}}
}

// artistPage is an artist's albums, oldest first, and all their songs.
func artistPage(v *MusicLib, name string, pick func([]*musicSong) []*musicSong) *libPage {
	return &libPage{title: name, empty: "No songs", build: func(a *App, all []*musicSong) []libRow {
		songs := pick(all)
		rows := libPlayRows(songs)
		rows = append(rows, libRow{label: "All songs", sub: songCount(len(songs)), art: artMusic, songs: songs, more: true, open: func(a *App) {
			v.push(a, songsPage(name, "No songs", func(a *App, s []*musicSong) []*musicSong { return pick(s) }))
		}})
		albums := groupSongs(songs, libAlbums)
		year := func(g *musicGroup) int {
			y := 0
			for _, s := range g.Songs {
				if s.Year > 0 && (y == 0 || s.Year < y) {
					y = s.Year
				}
			}
			return y
		}
		sort.SliceStable(albums, func(i, j int) bool {
			if albums[i].Unknown != albums[j].Unknown {
				return albums[j].Unknown
			}
			return year(albums[i]) < year(albums[j])
		})
		for _, g := range albums {
			g := g
			sub := songCount(len(g.Songs))
			if y := year(g); y > 0 {
				sub = itoa(y)
			}
			in := inGroup(libAlbums, g.Name, g.Sub, pick)
			rows = append(rows, libRow{label: g.Name, sub: sub, art: artQueue, songs: g.Songs, more: true, open: func(a *App) {
				v.push(a, songsPage(g.Name, "No songs", func(a *App, s []*musicSong) []*musicSong { return in(s) }))
			}})
		}
		return rows
	}}
}

// libPlayRows are Play all and Shuffle all, above a list with more than one song.
func libPlayRows(songs []*musicSong) []libRow {
	if len(songs) < 2 {
		return nil
	}
	return []libRow{
		{label: "Play all", sub: songCount(len(songs)), art: artPlay, songs: songs,
			open: func(a *App) { playSongs(a, songs, 0, false) }},
		{label: "Shuffle all", art: artRefresh, songs: songs,
			open: func(a *App) { playSongs(a, songs, rand.Intn(len(songs)), true) }},
	}
}

func songsPage(title, empty string, pick func(a *App, songs []*musicSong) []*musicSong) *libPage {
	return &libPage{title: title, empty: empty, build: func(a *App, all []*musicSong) []libRow {
		songs := pick(a, all)
		return append(libPlayRows(songs), songRows(songs)...)
	}}
}

// songRows lists songs with what tells them apart: the artist, or the album or length when that
// is the same for all of them.
func songRows(songs []*musicSong) []libRow {
	var rows []libRow
	oneArtist, oneAlbum := true, true
	for _, s := range songs {
		oneArtist = oneArtist && strings.EqualFold(s.Artist, songs[0].Artist)
		oneAlbum = oneAlbum && albumKey(s) == albumKey(songs[0]) && s.Album != ""
	}
	for _, s := range songs {
		r := libRow{label: s.name(), sub: s.Artist, song: s, songs: songs}
		if oneAlbum && s.Track > 0 {
			r.label = fmt.Sprintf("%d. %s", s.Track, r.label)
		}
		if r.sub == "" {
			r.sub = s.AlbumArtist
		}
		if oneArtist {
			r.sub = s.Album
			if oneAlbum || r.sub == "" {
				r.sub = ""
				if s.Dur > 0 {
					r.sub = songTime(s.Dur)
				}
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func songPaths(songs []*musicSong) []string {
	paths := make([]string, len(songs))
	for i, s := range songs {
		paths[i] = s.Path
	}
	return paths
}

// playSongs plays a list from song i and shows Now playing.
func playSongs(a *App, songs []*musicSong, i int, shuffle bool) {
	if len(songs) == 0 {
		a.notify("No songs here", true)
		return
	}
	a.musicPlayer().PlaySongs(songPaths(songs), i, shuffle)
	a.replace(&MusicNow{fx: newMusicFx(), last: time.Now()})
}

func (v *MusicLib) search(a *App) {
	a.push(newInput("SEARCH MUSIC", "Song, artist or album", "", 40, false, func(q string) {
		if q = strings.TrimSpace(q); q == "" {
			return
		}
		v.push(a, songsPage("\""+q+"\"", "Nothing found", func(a *App, s []*musicSong) []*musicSong { return searchSongs(s, q) }))
	}))
}

func (v *MusicLib) Animating(a *App) bool {
	return len(v.pages) > 1 && time.Since(v.page().shown).Seconds() < backNudge
}

func (v *MusicLib) Key(a *App, k cp0.Key) {
	v.refresh(a)
	if (k.Back() || isLeft(k)) && (k.Repeat || v.back(a)) {
		return
	}
	if isLeft(k) {
		a.snd.Play("bump") // the first page: only Esc leaves Music
		return
	}
	if musicKeys(a, k, "library") {
		return
	}
	p := v.page()
	n := len(p.rows)
	if k.Ch == '/' && !k.Repeat {
		v.search(a)
		return
	}
	if n == 0 {
		return
	}
	r := p.rows[p.sel]
	switch {
	case k.Name == "UP":
		p.sel = moveSel(p.sel, n, -1, k.Repeat)
		a.snd.Play("move")
	case k.Name == "DOWN":
		p.sel = moveSel(p.sel, n, 1, k.Repeat)
		a.snd.Play("move")
	case k.Name == "PGUP":
		p.sel = max(0, p.sel-musRows)
	case k.Name == "PGDN":
		p.sel = min(n-1, p.sel+musRows)
	case k.Repeat:
	case r.open != nil && (k.Name == "ENTER" || k.Name == "RIGHT" && r.more):
		a.snd.Play("select")
		r.open(a)
	case r.song != nil && k.Name == "ENTER":
		for i, s := range r.songs {
			if s == r.song {
				sh, _ := a.musicPlayer().playOrder()
				playSongs(a, r.songs, i, sh)
				return
			}
		}
	case k.Ch == 'a' || k.Ch == 'A':
		playSongs(a, r.songs, 0, false)
	case k.Ch == 'g' || k.Ch == 'G':
		v.genreKeyPressed(a, r)
	case (k.Ch == 'l' || k.Ch == 'L') && r.song != nil:
		toggleFavourite(a, r.song.Path)
		p.stale = true
	}
}

func toggleFavourite(a *App, path string) {
	if a.musicPlayer().lib.toggleFav(path) {
		a.snd.Play("toggle-on")
		a.notify("Added to Favourites", false)
	} else {
		a.snd.Play("toggle-off")
		a.notify("Removed from Favourites", false)
	}
}

func (v *MusicLib) Bar(a *App) []BarItem {
	return musicBar(a, "NOW", "QUEUE", artMusic, artQueue)
}

func (v *MusicLib) Draw(a *App) {
	v.refresh(a)
	g := a.g
	pl := a.musicPlayer()
	_, _, busy, done, total := pl.lib.all()
	p := v.page()
	title := musicASCII(p.title)
	if busy && total > 0 {
		title += fmt.Sprintf("  (reading tags %d/%d)", done, total)
	}
	v.backEnd = 0
	if n := len(v.pages); n > 1 {
		v.backEnd = backTitle(a, musicASCII(v.pages[n-2].title), title, time.Since(p.shown).Seconds())
	} else {
		pageTitle(a, title, artMusic)
	}
	x, y, w := 4, 19, W-8
	g.dsDetails(x, y, w, musRows*12+5)
	n := len(p.rows)
	if p.sel < p.top {
		p.top = p.sel
	}
	if p.sel >= p.top+musRows {
		p.top = p.sel - musRows + 1
	}
	p.top = max(0, min(p.top, n-musRows))
	if n == 0 {
		msg := p.empty
		if busy {
			msg = "Looking for songs..."
		}
		g.text(x+10, y+6, msg, cSub, 1, false)
	}
	st := pl.state()
	playing := ""
	if st.cur < len(st.tracks) {
		playing = st.tracks[st.cur]
	}
	if n > 0 { // first, under the text: it springs from row to row
		g.rect(x+3, y+3+(p.sel-p.top)*12+a.selOffset(v, p.sel, p.top, 12), w-10, 12, a.theme())
	}
	for i := 0; i < musRows && p.top+i < n; i++ {
		r := p.rows[p.top+i]
		ry := y + 3 + i*12
		ink, sub := cText, cSub
		if p.top+i == p.sel {
			ink = inkOn(a.theme())
			sub = mix(ink, a.theme(), 0.3)
		}
		switch {
		case r.song == nil:
			g.artIcon(x+13, ry+6, r.art, 10, ink)
		case r.song.Path == playing:
			for b, h := range []int{4, 7, 5} {
				g.rect(x+9+b*3, ry+10-h, 2, h, ink)
			}
		case pl.lib.stat(r.song.Path).Fav:
			g.artIcon(x+13, ry+6, artStar, 10, ink)
		}
		right := x + w - 12
		switch {
		case r.more: // the same arrow as Settings' rows
			g.glyph(right-1, ry+6, []string{"#..", "##.", "###", "##.", "#.."}, 1, sub)
			right -= 8
		case r.keycap != "":
			kw := textW(r.keycap, 1, false) + 8
			g.dsButton(right-kw+2, ry, kw, 12, cButton, false)
			g.text(right-kw+6, ry+1, r.keycap, cText, 1, false)
			right -= kw + 4
		}
		if r.sub != "" {
			s := fit(musicASCII(r.sub), w*2/5, 1, false)
			g.textR(right, ry+1, s, sub, 1, false)
			right -= textW(s, 1, false) + 8
		}
		g.text(x+22, ry+1, fit(musicASCII(r.label), right-(x+22), 1, false), ink, 1, false)
	}
	if n > musRows { // scroll bar
		h := musRows * 12
		th := max(6, h*musRows/n)
		ty := y + 3 + (h-th)*p.top/(n-musRows)
		g.rect(x+w-5, y+3, 2, h, cGridBG)
		g.rect(x+w-5, ty, 2, th, a.theme())
	}
}

// pickMusicDir chooses the library's folder, starting in dir.
func pickMusicDir(a *App, dir string, done func()) {
	l := page("MUSIC FOLDER", artFolder)
	l.Footer = fit(musicASCII(tilde(dir)), W-20, 1, false)
	l.Rows = append(l.Rows, &Row{Label: "Use this folder", Kind: rowAction, Do: func(a *App, r *Row) {
		p := a.musicPlayer()
		p.SetLibraryDir(dir)
		p.lib.scan(dir)
		a.pop()
		if a.musicLib != nil {
			a.musicLib.page().stale = true
		}
		a.notify("Reading the songs in "+musicASCII(tilde(dir)), false)
		if done != nil {
			done()
		}
	}})
	into := func(label, to string) {
		l.Rows = append(l.Rows, &Row{Label: label, Kind: rowLink, Do: func(a *App, r *Row) {
			a.pop()
			pickMusicDir(a, to, done)
		}})
	}
	if up := filepath.Dir(dir); up != dir {
		into("Up one folder", up)
	}
	if home := homeDir(); dir != home {
		into("Home", home)
	}
	for _, d := range []string{"/media", "/mnt"} { // SD cards and USB drives
		if dir != d && isDir(d) {
			into("Drives in "+d, d)
		}
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if p := filepath.Join(dir, e.Name()); !strings.HasPrefix(e.Name(), ".") && isDir(p) {
			into(musicASCII(e.Name())+"/", p)
		}
	}
	a.push(l)
}
