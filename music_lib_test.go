package main

import (
	"dslauncher/cp0"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func groupNames(g []*musicGroup) string {
	var out []string
	for _, x := range g {
		s := x.Name
		if x.Sub != "" {
			s += "/" + x.Sub
		}
		out = append(out, fmt.Sprintf("%s:%d", s, len(x.Songs)))
	}
	return strings.Join(out, " | ")
}

func songTitles(s []*musicSong) string {
	var out []string
	for _, x := range s {
		out = append(out, x.name())
	}
	return strings.Join(out, ",")
}

var testSongs = []*musicSong{
	{Path: "/m/1/a.mp3", Title: "Second", Artist: "The Blue Owls", Album: "Night Flight", AlbumArtist: "The Blue Owls", Genre: "Rock; Blues", Year: 1999, Track: 2, Mod: 10},
	{Path: "/m/1/b.mp3", Title: "First", Artist: "The Blue Owls feat. Mara", Album: "Night Flight", AlbumArtist: "The Blue Owls", Genre: "rock", Year: 1999, Track: 1, Mod: 20},
	{Path: "/m/1/c.mp3", Title: "Encore", Artist: "The Blue Owls", Album: "Night Flight", AlbumArtist: "The Blue Owls", Genre: "Rock", Year: 1999, Track: 1, Disc: 2, Mod: 30},
	{Path: "/m/2/d.mp3", Title: "Dawn", Artist: "the blue owls", Album: "Early", AlbumArtist: "the blue owls", Year: 1994, Track: 1, Mod: 40},
	{Path: "/m/3/e.mp3", Title: "Hit One", Artist: "Cara", Album: "Greatest Hits", AlbumArtist: "Cara", Year: 2021, Composer: "J. Poe", Mod: 50},
	{Path: "/m/4/f.mp3", Title: "Hit Two", Artist: "Zed", Album: "Greatest Hits", AlbumArtist: "Zed", Year: 2020, Mod: 60},
	{Path: "/m/5/g.mp3", Title: "Mix A", Artist: "Cara", Album: "Summer Mix", Year: 2021, Mod: 70},
	{Path: "/m/5/h.mp3", Title: "Mix B", Artist: "Zed", Album: "Summer Mix", Year: 2021, Mod: 80},
	{Path: "/m/6/i.mp3", Title: "Mix C", Artist: "Cara", Album: "Party", AlbumArtist: "Various Artists", Mod: 90},
	{Path: "/m/untagged.mp3", Mod: 100},
}

func TestMusicGroups(t *testing.T) {
	for _, x := range []struct {
		kind int
		want string
	}{
		{libArtists, "The Blue Owls:4 | Cara:3 | Zed:2 | Unknown artist:1"}, // B, C, Z: not under "The"
		{libAlbums, "Early/the blue owls:1 | Greatest Hits/Cara:1 | Greatest Hits/Zed:1 | Night Flight/The Blue Owls:3 | " +
			"Party/Various artists:1 | Summer Mix/Various artists:2 | Unknown album:1"},
		{libGenres, "Blues:1 | Rock:3 | Unknown genre:7"},
		{libYears, "2021:3 | 2020:1 | 1999:3 | 1994:1 | Unknown year:2"},
		{libDecades, "2020s:4 | 1990s:4 | Unknown year:2"},
		{libComposers, "J. Poe:1 | Unknown composer:9"},
	} {
		if got := groupNames(groupSongs(testSongs, x.kind)); got != x.want {
			t.Errorf("kind %d:\n got %s\nwant %s", x.kind, got, x.want)
		}
	}
	// an artist's songs: albums oldest first, then disc and track
	if got := songTitles(groupSongs(testSongs, libArtists)[0].Songs); got != "Dawn,First,Second,Encore" {
		t.Errorf("artist's songs: %s", got)
	}
	stats := map[string]musicStat{"/m/1/a.mp3": {Plays: 5, Last: 100}, "/m/2/d.mp3": {Plays: 2, Last: 300}, "/m/3/e.mp3": {Fav: true}}
	for kind, want := range map[int]string{smartFavourites: "Hit One", smartRecent: "Dawn,Second", smartMost: "Second,Dawn"} {
		if got := songTitles(smartSongs(testSongs, stats, kind)); got != want {
			t.Errorf("smart %d: %s, want %s", kind, got, want)
		}
	}
	if got := songTitles(smartSongs(testSongs, stats, smartAdded)); !strings.HasPrefix(got, "untagged,Mix C,Mix B") {
		t.Errorf("recently added: %s", got)
	}
	if got := songTitles(searchSongs(testSongs, " MIX zed ")); got != "Mix B" {
		t.Errorf("search: %s", got)
	}
}

func TestMusicTagParsing(t *testing.T) {
	for v, want := range map[string]int{"1999": 1999, "1999-05-04": 1999, "04/05/1987": 1987, "19990504": 1999,
		"2003-01-01T00:00:00Z": 2003, "": 0, "unknown": 0, "0": 0, "12345": 0} {
		if got := tagYear(v); got != want {
			t.Errorf("year %q: %d, want %d", v, got, want)
		}
	}
	if tagNumber("7/12") != 7 || tagNumber(" 3 ") != 3 || tagNumber("x") != 0 || tagNumber("-4") != 0 {
		t.Error("track numbers")
	}
	s := &musicSong{Path: "/x.opus"}
	parseMusicTags(s, `{"format":{"duration":"12.5","tags":{}},"streams":[{"tags":{"TITLE":"T","ALBUM ARTIST":"AA","DATE":"2001","ORIGINALDATE":"1980-02-03"}}]}`)
	if s.Title != "T" || s.AlbumArtist != "AA" || s.Year != 1980 || s.Dur != 12.5 {
		t.Errorf("stream tags: %+v", s)
	}
	parseMusicTags(s, "not json")
}

// taggedSong makes a real tagged song with ffmpeg.
func taggedSong(t *testing.T, path string, secs float64, tags ...string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:duration=%g", secs)}
	for _, tag := range tags {
		args = append(args, "-metadata", tag)
	}
	if out, err := exec.Command("ffmpeg", append(args, path)...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg can't make %s: %s", filepath.Ext(path), out)
	}
}

func TestMusicLibraryScan(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("no ffprobe here")
	}
	dir := t.TempDir()
	t.Setenv("DSL_CONFIG", filepath.Join(dir, "conf", "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	os.Remove(musicLibPath())
	defer os.Remove(musicLibPath())
	music := filepath.Join(dir, "Music")
	taggedSong(t, filepath.Join(music, "one.mp3"), 1, "title=One", "artist=Ann", "album=Alpha", "album_artist=Ann", "genre=Jazz", "date=1975-03-01", "track=3/9", "disc=1", "composer=Bo")
	taggedSong(t, filepath.Join(music, "sub", "two.flac"), 1, "title=Two", "artist=Ben", "genre=Pop", "date=2010")
	taggedSong(t, filepath.Join(music, "sub", "three.ogg"), 1, "title=Three", "artist=Cy", "album=Gamma", "date=1988")
	taggedSong(t, filepath.Join(music, "four.m4a"), 1, "title=Four", "artist=Di", "album_artist=Di & Co", "genre=Soul", "date=2022")
	os.WriteFile(filepath.Join(music, "broken.mp3"), []byte("not a song"), 0o644)
	os.WriteFile(filepath.Join(music, ".hidden.mp3"), []byte("x"), 0o644)

	done := func(l *musicLibrary) func() bool {
		return func() bool { _, _, busy, _, _ := l.all(); return !busy }
	}
	l := newMusicLibrary()
	l.scan(music)
	waitFor(t, "the scan", 30*time.Second, done(l))
	songs, _, _, read, _ := l.all()
	if len(songs) != 5 || read != 5 {
		t.Fatalf("%d songs, %d read", len(songs), read)
	}
	s := l.song(filepath.Join(music, "one.mp3"))
	if s.Title != "One" || s.AlbumArtist != "Ann" || s.Genre != "Jazz" || s.Year != 1975 || s.Track != 3 || s.Composer != "Bo" || math.Abs(s.Dur-1) > 0.2 {
		t.Errorf("mp3 tags: %+v", *s)
	}
	for file, want := range map[string]string{"sub/two.flac": "Two/Ben/2010", "sub/three.ogg": "Three/Cy/1988", "four.m4a": "Four/Di & Co/2022", "broken.mp3": "broken//0"} {
		s := l.song(filepath.Join(music, filepath.FromSlash(file)))
		if got := fmt.Sprintf("%s/%s/%d", s.name(), s.by(), s.Year); got != want {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
	}

	// next time nothing is read again but what changed; what's gone is dropped
	os.Remove(filepath.Join(music, "four.m4a"))
	taggedSong(t, filepath.Join(music, "sub", "two.flac"), 1.5, "title=Two again")
	l = newMusicLibrary()
	l.scan(music)
	waitFor(t, "the second scan", 30*time.Second, done(l))
	if songs, _, _, read, _ = l.all(); len(songs) != 4 || read != 1 {
		t.Errorf("second scan: %d songs, %d read", len(songs), read)
	}
	if s := l.song(filepath.Join(music, "sub", "two.flac")); s == nil || s.Title != "Two again" {
		t.Errorf("the changed song: %+v", s)
	}
	// a missing folder (an SD card that isn't in) keeps the library
	l.scan(filepath.Join(dir, "nowhere"))
	waitFor(t, "the empty scan", 5*time.Second, done(l))
	if songs, _, _, _, _ = l.all(); len(songs) != 4 {
		t.Errorf("a missing folder emptied the library: %d", len(songs))
	}

	if !l.toggleFav("/a") || l.toggleFav("/a") {
		t.Error("favourites")
	}
	l.countPlay("/b")
	l.countPlay("/b")
	if st := newMusicLibrary().stat("/b"); st.Plays != 2 || st.Last == 0 {
		t.Errorf("plays weren't kept: %+v", st)
	}
}

// After Duo restarts, Music carries on with the same queue, song, place and order.
func TestMusicResume(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg here")
	}
	dir := t.TempDir()
	t.Setenv("DSL_CONFIG", filepath.Join(dir, "config"))
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	quiet := func(string, bool) {}
	var paths []string
	for i := 0; i < 5; i++ {
		p := filepath.Join(dir, fmt.Sprintf("%d.wav", i))
		writeTone(t, p, 300, 20)
		paths = append(paths, p)
	}
	p := newMusicPlayer(true, quiet)
	if p.wasRestored() || len(p.state().tracks) != 0 {
		t.Fatal("nothing to restore yet")
	}
	p.PlaySongs(paths, 2, true)
	waitFor(t, "the length", 5*time.Second, func() bool { return p.state().meta.dur > 10 })
	p.Seek(9)
	waitFor(t, "playback at 9 s", 5*time.Second, func() bool { st := p.state(); return st.pos > 9.3 && st.playing })
	order := fmt.Sprint(p.order)
	at := p.state().pos
	p.Stop() // Duo closes

	p = newMusicPlayer(true, quiet)
	st := p.state()
	if st.playing || st.cur != 2 || len(st.tracks) != 5 || math.Abs(st.pos-at) > 0.5 || !p.wasRestored() {
		t.Fatalf("restored: cur %d of %d at %.1f (was %.1f), playing %v", st.cur, len(st.tracks), st.pos, at, st.playing)
	}
	if fmt.Sprint(p.order) != order {
		t.Errorf("order %v, was %s", p.order, order)
	}
	p.Resume()
	waitFor(t, "it to carry on", 5*time.Second, func() bool { st := p.state(); return st.playing && st.pos > at+0.2 })
	if p.wasRestored() {
		t.Error("only the first time")
	}
	p.Toggle()
	p.Stop()

	// the song is gone: the next one still there, from its start
	os.Remove(paths[2])
	os.Remove(paths[0])
	p = newMusicPlayer(true, quiet)
	st = p.state()
	if len(st.tracks) != 3 || st.tracks[st.cur] != paths[3] || st.pos != 0 || len(p.order) != 3 {
		t.Errorf("with songs gone: %v cur %d at %.1f, order %v", st.tracks, st.cur, st.pos, p.order)
	}
	p.Stop()

	// damaged files are ignored
	for _, bad := range []string{"", "{", `{"tracks":["` + filepath.ToSlash(paths[1]) + `"],"order":[7,-1,0,0]}`} {
		os.WriteFile(musicQueuePath(), []byte(bad), 0o644)
		os.WriteFile(musicPosPath(), []byte("index=99\npos=x\npath="), 0o644)
		p = newMusicPlayer(true, quiet)
		if n := len(p.state().tracks); n > 0 && (len(p.order) != n || p.state().cur != 0) {
			t.Errorf("%q: order %v cur %d", bad, p.order, p.state().cur)
		}
	}
}

func TestMusicLibraryScreens(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	a, _ := touchApp(t, 5)
	a.sim = true
	t.Setenv("DSL_CONFIG", filepath.Join(dir, "config"))
	p := a.musicPlayer()
	defer p.Stop()
	l := p.lib
	l.mu.Lock()
	l.loaded, l.songs, l.rev = true, testSongs, 1
	for _, s := range testSongs {
		l.byPath[s.Path] = s
	}
	l.mu.Unlock()
	a.push(&MusicNow{fx: newMusicFx()})
	a.musicLib = &MusicLib{}
	a.musicLib.push(a, libRoot(a.musicLib))
	a.replace(a.musicLib)
	v := a.musicLib
	touchShot(t, a, "lib-root")
	key := func(k cp0.Key) { v.Key(a, k) }
	enter := cp0.Key{Name: "ENTER"}

	key(enter) // Artists
	touchShot(t, a, "lib-artists")
	if v.page().title != "Artists" || len(v.page().rows) != 4 {
		t.Fatalf("artists: %s, %d rows", v.page().title, len(v.page().rows))
	}
	key(enter) // The Blue Owls: two albums
	touchShot(t, a, "lib-artist")
	rows := v.page().rows
	if len(rows) != 5 || rows[3].label != "Early" || rows[4].sub != "1999" {
		t.Fatalf("artist page: %+v", rows)
	}
	v.page().sel = 4
	key(enter) // Night Flight
	touchShot(t, a, "lib-album")
	if rows = v.page().rows; len(rows) != 5 || rows[2].label != "1. First" {
		t.Fatalf("album: %+v", rows)
	}
	v.page().sel = 3
	key(cp0.Key{Ch: 'l'})
	if !l.stat("/m/1/a.mp3").Fav {
		t.Error("L should mark a favourite")
	}
	// new songs arrive while it's open: the chosen row stays chosen
	l.mu.Lock()
	l.songs = append([]*musicSong{{Path: "/m/1/z.mp3", Title: "Zero", Artist: "The Blue Owls", AlbumArtist: "The Blue Owls",
		Album: "Night Flight", Year: 1999, Track: 0}}, testSongs...)
	l.rev++
	l.mu.Unlock()
	a.draw()
	if r := v.page().rows[v.page().sel]; r.song == nil || r.song.Title != "Second" {
		t.Errorf("the chosen row moved to %q", r.label)
	}
	key(cp0.Key{Name: "LEFT"})
	if v.page().title != "The Blue Owls" || v.page().sel != 4 {
		t.Errorf("back: %s row %d", v.page().title, v.page().sel)
	}
	key(cp0.Key{Name: "BACKSPACE"})
	key(cp0.Key{Name: "BACKSPACE"})
	key(cp0.Key{Name: "BACKSPACE"}) // stays on the first page
	if len(v.pages) != 1 || a.top() != View(v) {
		t.Fatalf("%d pages, top %T", len(v.pages), a.top())
	}
	for i, r := range v.page().rows { // every group opens and draws
		if r.label == "Search" || r.label == "Folders" || r.label == "Music folder" {
			continue
		}
		v.page().sel = i
		key(enter)
		if len(v.pages) != 2 {
			t.Fatalf("%s didn't open", r.label)
		}
		touchShot(t, a, "lib-"+strings.ReplaceAll(strings.ToLower(r.label), " ", "-"))
		key(cp0.Key{Name: "LEFT"})
	}
	tap(a, 100, 22+12*2+5) // Songs
	if v.page().title != "Songs" {
		t.Errorf("tap opened %s", v.page().title)
	}
	swipe(a, 60, 80, 160, 80, 6, 200*time.Millisecond) // a swipe to the right goes back
	if len(v.pages) != 1 {
		t.Errorf("swipe back: %d pages", len(v.pages))
	}
	pickMusicDir(a, dir, nil)
	touchShot(t, a, "lib-folder")
}
