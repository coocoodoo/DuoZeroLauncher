package main

import (
	"dslauncher/cp0"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSplitGenres(t *testing.T) {
	for tag, want := range map[string]string{
		"": "", "Music": "", "People & Blogs": "", "people and blogs": "", "Gaming": "", "(none)": "", " - ": "", "17": "",
		"Dub Step": "Dubstep", "DUBSTEP": "Dubstep", "dub-step": "Dubstep", "Drumstep": "Drumstep",
		"Rock; Blues": "Rock,Blues", "Rock/Pop": "Rock,Pop", "Rock, rock , ROCK": "Rock", "Rock\x00Soul": "Rock,Soul",
		"Hip-Hop/Rap": "Hip-Hop/Rap", "hiphop": "Hip-Hop/Rap", "Rap; Pop": "Hip-Hop/Rap,Pop", "Hip-Hop/Rap; Pop/Rock": "Hip-Hop/Rap,Pop,Rock",
		"R&B/Soul": "R&B", "RnB": "R&B", "Drum n Bass": "Drum & Bass", "Folk, World, & Country": "Folk, World, & Country",
		"Music; Jazz": "Jazz", "edm": "EDM", "deep house": "Deep House", "UK GARAGE": "UK Garage", "EBM": "EBM",
		"AlternRock": "Alternative", "Video Game Music": "Game Music", "Lo-Fi Hip Hop": "Lo-Fi", "Electronica|Trance": "Electronic,Trance",
	} {
		if got := strings.Join(splitGenres(tag), ","); got != want {
			t.Errorf("%q: %q, want %q", tag, got, want)
		}
	}
}

func TestGenreFromWords(t *testing.T) {
	for title, want := range map[string]string{
		"HEAVY DUBSTEP MIX 2026":      "Dubstep",
		"RIDDIM DUBSTEP MIX":          "Dubstep,Riddim",
		"Cave Walk (Pure 8-Bit)":      "Chiptune",
		"Song (feat. Hatsune Miku)":   "Vocaloid",
		"曲 feat.初音ミクと":                "Vocaloid", // in the middle of Japanese text
		"Night Drive | Cyberpunk Mix": "Cyberpunk",
		"[CORE] Hardtekk & Jumpstyle": "Hardtekk,Jumpstyle",
		"one_techno_two":              "Techno",
		// not the genre: inside other words, or words that mean other things
		"Technology":        "",
		"Posthumous Ghosts": "",
		"The Lost Boleroes": "",
		"Rock Me Baby":      "",
		"House of Cards":    "",
		"128bit Love":       "",
		"":                  "",
	} {
		if got := strings.Join(genreFromWords(&musicSong{Path: "/m/x.mp3", Title: title}), ","); got != want {
			t.Errorf("%q: %q, want %q", title, got, want)
		}
	}
	if g := genreFromWords(&musicSong{Path: "/m/My Phonk Song.mp3"}); len(g) != 1 || g[0] != "Phonk" {
		t.Errorf("from the file name: %v", g)
	}
}

func genreLine(songs []*musicSong) string {
	var out []string
	for _, s := range songs {
		out = append(out, fmt.Sprintf("%s=%s/%d", s.Title, strings.Join(s.genres, "+"), s.genreFrom))
	}
	return strings.Join(out, " ")
}

func TestResolveGenres(t *testing.T) {
	songs := []*musicSong{
		{Path: "/m/a", Title: "a", Album: "Mix", Genre: "Dub Step"},
		{Path: "/m/b", Title: "b", Album: "Mix", Genre: "DUBSTEP"},
		{Path: "/m/c", Title: "c", Album: "mix", Genre: "Music"}, // a YouTube category: its album decides
		{Path: "/m/d", Title: "d", Album: "Mix", Genre: "Drumstep"},
		{Path: "/other/e", Title: "e", Album: "Mix"}, // another folder's "Mix"
		{Path: "/m/f", Title: "f", Album: "Solo", Genre: "Jazz"},
		{Path: "/m/g", Title: "g", Album: "Solo"}, // one tagged song says too little
		{Path: "/m/h", Title: "phonk h"},
		{Path: "/m/i", Title: "phonk i", Genre: "Jazz"}, // a tag beats a guess
		{Path: "/m/j", Title: "j", Genre: "NU METAL"},
		{Path: "/m/k", Title: "k", Genre: "nu-metal"},
		{Path: "/m/l", Title: "l", Genre: "Nu-Metal"},
		{Path: "/m/m", Title: "m", Genre: "Nu-Metal"},
	}
	stats := map[string]musicStat{"/m/b": {Genre: "Riddim"}, "/m/h": {Genre: "my own"}}
	got := genreLine(resolveGenres(songs, stats, true))
	want := "a=Dubstep/2 b=Riddim/1 c=/0 d=Drumstep/2 e=/0 f=Jazz/2 g=/0 phonk h=My Own/1 phonk i=Jazz/2 j=Nu-Metal/2 k=Nu-Metal/2 l=Nu-Metal/2 m=Nu-Metal/2"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	got = genreLine(resolveGenres(songs[:8], nil, true))
	want = "a=Dubstep/2 b=Dubstep/2 c=Dubstep/3 d=Drumstep/2 e=/0 f=Jazz/2 g=/0 phonk h=Phonk/4"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got = genreLine(resolveGenres(songs[2:8], nil, false)); got != "c=/0 d=Drumstep/2 e=/0 f=Jazz/2 g=/0 phonk h=/0" {
		t.Errorf("guessing off: %s", got)
	}
	if songs[0].genres != nil {
		t.Error("listed songs must not change")
	}
}

func genreApp(t *testing.T) (*App, *MusicLib, *musicLibrary) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	a, _ := touchApp(t, 5)
	a.sim = true
	p := a.musicPlayer()
	t.Cleanup(p.Stop)
	l := p.lib
	l.mu.Lock()
	l.loaded = true
	l.resolveLocked([]*musicSong{
		{Path: "/m/a", Title: "Deep Water", Artist: "Kilo", Album: "Tides", Genre: "Dub Step", Year: 2013},
		{Path: "/m/b", Title: "Undertow", Artist: "Kilo", Album: "Tides", Genre: "DUBSTEP", Year: 2013},
		{Path: "/m/c", Title: "Riptide", Artist: "Kilo feat. Vee", Album: "Tides", Genre: "Music", Year: 2013},
		{Path: "/m/d", Title: "BIG DUBSTEP MIX", Artist: "Channel Nine", Genre: "People & Blogs"},
		{Path: "/m/e", Title: "Old Street", Artist: "Rosa", Album: "Nights", Genre: "Jazz"},
		{Path: "/m/f", Title: "Who Knows", Artist: "Rosa", Genre: "Music"},
		{Path: "/m/g", Title: "Nobody", Artist: "Someone"},
	})
	l.mu.Unlock()
	v := &MusicLib{}
	a.musicLib = v
	v.push(a, libRoot(v))
	a.push(v)
	return a, v, l
}

func (v *MusicLib) choose(t *testing.T, label string) {
	t.Helper()
	for i, r := range v.page().rows {
		if r.label == label {
			v.page().sel = i
			return
		}
	}
	t.Fatalf("no %q on %q: %+v", label, v.page().title, v.page().rows)
}

// Finding a genre, looking round it, and the way back.
func TestGenreScreens(t *testing.T) {
	a, v, l := genreApp(t)
	left, right, enter := cp0.Key{Name: "LEFT"}, cp0.Key{Name: "RIGHT"}, cp0.Key{Name: "ENTER"}
	rows := func() string {
		var out []string
		for _, r := range v.page().rows {
			out = append(out, r.label+":"+r.sub)
		}
		return strings.Join(out, " ")
	}
	a.draw()
	if v.backEnd != 0 {
		t.Error("the first page has nothing to go back to")
	}
	v.choose(t, "Genres")
	v.Key(a, right)
	if got := rows(); got != "Dubstep:4 songs Jazz:1 song Unknown genre:2 songs" {
		t.Fatalf("genres: %s", got)
	}
	touchShot(t, a, "genres")
	if v.backEnd == 0 || !v.Animating(a) {
		t.Error("a page just opened should have a back key, moving")
	}
	v.page().shown = time.Now().Add(-time.Minute)
	if v.Animating(a) {
		t.Error("the arrow should stop")
	}
	v.Key(a, right)
	touchShot(t, a, "genre")
	if got := rows(); !strings.HasPrefix(got, "Play all:4 songs Shuffle all: Artists:3 Change genre:") {
		t.Fatalf("a genre: %s", got)
	}

	// RIGHT only goes into rows with an arrow: it never plays or changes anything
	for _, r := range []string{"Play all", "Change genre", "Undertow"} {
		v.choose(t, r)
		v.Key(a, right)
		if a.top() != View(v) || len(v.pages) != 3 || len(a.music.state().tracks) != 0 {
			t.Fatalf("RIGHT on %s did something", r)
		}
	}
	v.choose(t, "Artists")
	v.Key(a, right)
	touchShot(t, a, "genre-artists")
	if v.page().title != "Artists" || len(v.pages) != 4 {
		t.Fatalf("%s, %d pages", v.page().title, len(v.pages))
	}
	// back with the left arrow, or a tap on the key
	v.Key(a, left)
	if v.page().title != "Dubstep" || v.page().rows[v.page().sel].label != "Artists" {
		t.Errorf("back: %s, %s", v.page().title, v.page().rows[v.page().sel].label)
	}
	a.draw()
	tap(a, float64(v.backEnd+30), 8) // beside the key: nothing
	if len(v.pages) != 3 {
		t.Error("a tap on the title went back")
	}
	tap(a, 12, 8)
	if v.page().title != "Genres" {
		t.Errorf("tap on the back key: %s", v.page().title)
	}

	// choosing a genre: one song, then a whole group, then back to automatic
	v.choose(t, "Unknown genre")
	v.Key(a, enter)
	touchShot(t, a, "genre-unknown")
	v.choose(t, "Nobody")
	v.Key(a, cp0.Key{Ch: 'g'})
	touchShot(t, a, "genre-pick")
	list := a.top().(*RowList)
	if list.Rows[0].Value != "none yet" || list.Rows[1].Label != "Dubstep" || list.Rows[len(list.Rows)-1].Label != "Type a new one" {
		t.Fatalf("choices: %+v", list.Rows)
	}
	list.Sel = 2 // Jazz
	list.Key(a, enter)
	if s := l.song("/m/g"); a.top() != View(v) || strings.Join(s.genres, "") != "Jazz" || s.genreFrom != genreChosen {
		t.Fatalf("chosen: %v from %d, top %T", s.genres, s.genreFrom, a.top())
	}
	a.draw()
	if got := rows(); strings.Contains(got, "Nobody") || !strings.Contains(got, "Who Knows") {
		t.Errorf("the song should have left this page: %s", got)
	}
	v.Key(a, left)
	v.Key(a, left)
	v.Key(a, cp0.Key{Ch: 'g'}) // the first page: nothing to choose for
	if a.top() != View(v) {
		t.Fatalf("G on the first page: %T", a.top())
	}
	v.choose(t, "Artists")
	v.Key(a, right)
	v.choose(t, "Kilo")
	v.Key(a, cp0.Key{Ch: 'G'})
	list = a.top().(*RowList)
	if list.Rows[0].Label != "These 2 songs" {
		t.Errorf("group: %q", list.Rows[0].Label)
	}
	list.Sel = len(list.Rows) - 1
	list.Key(a, enter) // type a new one
	in, ok := a.top().(*Input)
	if !ok {
		t.Fatalf("%T", a.top())
	}
	in.text = []rune("sea shanties")
	in.Key(a, enter)
	if g := l.song("/m/a").genres; len(g) != 1 || g[0] != "Sea Shanties" {
		t.Errorf("typed: %v", g)
	}
	// kept, and the rest of the stats too
	l.countPlay("/m/a")
	if st := newMusicLibrary().stat("/m/a"); st.Genre != "Sea Shanties" || st.Plays != 1 {
		t.Errorf("kept: %+v", st)
	}
	v.Key(a, cp0.Key{Ch: 'g'})
	list = a.top().(*RowList)
	if last := list.Rows[len(list.Rows)-1]; last.Label != "Automatic" || list.Rows[0].Value != "Sea Shanties" || list.Footer != "Now: your choice" {
		t.Fatalf("%q %q %q", last.Label, list.Rows[0].Value, list.Footer)
	}
	touchShot(t, a, "genre-automatic")
	list.Sel = len(list.Rows) - 1
	list.Key(a, enter)
	if s := l.song("/m/a"); strings.Join(s.genres, "") != "Dubstep" || newMusicLibrary().stat("/m/a").Genre != "" {
		t.Errorf("automatic: %v", s.genres)
	}

	// guesses can be turned off, and it's remembered
	a.music.SetGuess(false)
	if g := l.song("/m/d").genres; len(g) != 0 || l.song("/m/c").genreFrom != genreNone {
		t.Errorf("still guessing: %v", g)
	}
	p := newMusicPlayer(true, func(string, bool) {})
	if p.lib.guessing() {
		t.Error("the setting wasn't kept")
	}
	a.push(musicSettingsPage(a))
	a.top().(*RowList).Sel = len(a.top().(*RowList).Rows) - 1
	touchShot(t, a, "genre-settings")
}

// Folders has the back key too, except at the very top.
func TestFoldersBackKey(t *testing.T) {
	a, _, _ := genreApp(t)
	dir := filepath.Join(t.TempDir(), "Music", "Rock")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "a.mp3"), []byte("x"), 0o644)
	f := newMusicFiles(a, dir)
	a.replace(f)
	touchShot(t, a, "folders")
	if f.backEnd == 0 {
		t.Fatal("no back key")
	}
	tap(a, 12, 8)
	if f.dir != filepath.Dir(dir) || f.names[f.sel] != "Rock" {
		t.Errorf("up: %s, on %q", f.dir, f.names[f.sel])
	}
	for i := 0; i < 30; i++ {
		f.Key(a, cp0.Key{Name: "LEFT"})
	}
	a.draw()
	if f.backEnd != 0 || f.Animating(a) {
		t.Error("the top folder has nothing above it")
	}
}

func TestBackNudge(t *testing.T) {
	moves := 0
	for ms, was := 0, 0; ms < 3000; ms += 10 {
		s := backShift(float64(ms) / 1000)
		if s > 0 && was == 0 {
			moves++
		}
		if was = s; s > 0 && float64(ms)/1000 >= backNudge {
			t.Fatal("still moving")
		}
	}
	if moves != 2 || backShift(-1) != 0 {
		t.Errorf("%d nudges, want 2", moves)
	}
}

// DSL_LIB=<music-library.json> shows how a real library is sorted.
func TestRealLibrary(t *testing.T) {
	path := os.Getenv("DSL_LIB")
	if path == "" {
		t.Skip("set DSL_LIB")
	}
	var f musicLibFile
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		t.Fatal(err)
	}
	start := time.Now()
	songs := resolveGenres(f.Songs, nil, true)
	took := time.Since(start)
	from := map[int]int{}
	for _, s := range songs {
		from[s.genreFrom]++
	}
	t.Logf("%d songs in %v; tag %d, album %d, words %d, none %d", len(songs), took, from[genreTag], from[genreAlbum], from[genreWords], from[genreNone])
	for _, g := range groupSongs(songs, libGenres) {
		t.Logf("== %s: %d", g.Name, len(g.Songs))
		for _, s := range g.Songs {
			t.Logf("     %s | %s  (%s)", s.name(), s.by(), genreFromText[s.genreFrom])
		}
	}
}
