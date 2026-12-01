package main

// Music's library: every song in the music folder, sorted by its tags into artists, albums,
// genres, years and so on. ffprobe reads the tags in the background, one song at a time, and
// they are kept in ~/.cache/dslauncher/music-library.json by path, size and date, so each song
// is read once. Favourites and play counts are kept in ~/.config/dslauncher/music-stats.json.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const musicLibMax = 10000

type musicSong struct {
	Path        string  `json:"p"`
	Size        int64   `json:"s"`
	Mod         int64   `json:"m"` // when the file changed (Unix seconds): "recently added"
	Title       string  `json:"t,omitempty"`
	Artist      string  `json:"a,omitempty"`
	AlbumArtist string  `json:"aa,omitempty"`
	Album       string  `json:"al,omitempty"`
	Genre       string  `json:"g,omitempty"`
	Composer    string  `json:"c,omitempty"`
	Year        int     `json:"y,omitempty"`
	Track       int     `json:"n,omitempty"`
	Disc        int     `json:"d,omitempty"`
	Dur         float64 `json:"l,omitempty"`
	Tagged      bool    `json:"ok,omitempty"` // its tags were read (even if it has none)

	// worked out, not kept (music_genre.go)
	genres    []string
	genreFrom int
	hints     []string // genres its name suggests, once hinted
	hinted    bool
}

// name is the song's title, or its file name.
func (s *musicSong) name() string {
	if s.Title != "" {
		return s.Title
	}
	return strings.TrimSuffix(filepath.Base(s.Path), filepath.Ext(s.Path))
}

// by is the artist the song is listed under: the album's artist, so that guests ("feat.") don't
// become artists of their own; on compilations the song's own.
func (s *musicSong) by() string {
	if aa := s.AlbumArtist; aa != "" && !variousArtists(aa) {
		return aa
	}
	if s.Artist != "" {
		return s.Artist
	}
	return s.AlbumArtist
}

func variousArtists(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "various artists", "various", "va", "v.a.", "v/a":
		return true
	}
	return false
}

type musicStat struct {
	Plays int    `json:"plays,omitempty"`
	Last  int64  `json:"last,omitempty"`
	Fav   bool   `json:"fav,omitempty"`
	Genre string `json:"genre,omitempty"` // chosen by the user
}

type musicLibrary struct {
	mu      sync.Mutex
	songs   []*musicSong // never changed once here: a song read again is replaced
	byPath  map[string]*musicSong
	stats   map[string]musicStat
	guess   bool // work out missing genres
	root    string
	loaded  bool
	scanned bool
	busy    bool
	again   bool // asked to scan while busy
	done    int  // tags read so far, out of total
	total   int
	rev     int    // bumps when the songs change
	changed func() // the songs changed, or the scan moved on (called without the lock)
}

func musicLibPath() string   { return filepath.Join(cacheDir(), "music-library.json") }
func musicStatsPath() string { return filepath.Join(filepath.Dir(configPath()), "music-stats.json") }

type musicLibFile struct {
	Root  string       `json:"root"`
	Songs []*musicSong `json:"songs"`
}

func newMusicLibrary() *musicLibrary {
	l := &musicLibrary{byPath: map[string]*musicSong{}, stats: map[string]musicStat{}, guess: true}
	if b, err := os.ReadFile(musicStatsPath()); err == nil {
		json.Unmarshal(b, &l.stats)
		if l.stats == nil {
			l.stats = map[string]musicStat{}
		}
	}
	return l
}

// loadLocked reads the kept library (once, when it's first needed).
func (l *musicLibrary) loadLocked() {
	if l.loaded {
		return
	}
	l.loaded = true
	var f musicLibFile
	if b, err := os.ReadFile(musicLibPath()); err == nil && json.Unmarshal(b, &f) == nil {
		l.root = f.Root
		var songs []*musicSong
		for _, s := range f.Songs {
			if s != nil && s.Path != "" {
				songs = append(songs, s)
			}
		}
		l.resolveLocked(songs)
	}
}

func (l *musicLibrary) song(path string) *musicSong {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	return l.byPath[path]
}

// all is every song, which version of the library it is, and how far the scan is.
func (l *musicLibrary) all() (songs []*musicSong, rev int, busy bool, done, total int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	return l.songs, l.rev, l.busy, l.done, l.total
}

// scan brings the library up to date with root, in the background. Songs already known (same
// size and date) aren't read again.
func (l *musicLibrary) scan(root string) {
	l.mu.Lock()
	l.loadLocked()
	if l.busy {
		l.again = l.again || root != l.root
		l.root = root
		l.mu.Unlock()
		return
	}
	l.busy, l.root, l.done, l.total = true, root, 0, 0
	l.mu.Unlock()
	go func() {
		for {
			l.scanOnce(root)
			l.mu.Lock()
			if !l.again {
				l.busy, l.scanned = false, true
				l.mu.Unlock()
				l.tell()
				return
			}
			l.again, root = false, l.root
			l.mu.Unlock()
		}
	}()
}

func (l *musicLibrary) tell() {
	if l.changed != nil {
		l.changed()
	}
}

func (l *musicLibrary) scanOnce(root string) {
	if !isDir(root) {
		return // an SD card that isn't in: keep what's known
	}
	var songs []*musicSong
	var read []int
	for _, path := range walkMusic(root, musicLibMax) {
		fi, err := os.Stat(path)
		if err != nil {
			continue
		}
		if old := l.song(path); old != nil && old.Tagged && old.Size == fi.Size() && old.Mod == fi.ModTime().Unix() {
			songs = append(songs, old)
			continue
		}
		read = append(read, len(songs))
		songs = append(songs, &musicSong{Path: path, Size: fi.Size(), Mod: fi.ModTime().Unix()})
	}
	put := func(keep bool) {
		l.mu.Lock()
		l.resolveLocked(songs)
		copy(songs, l.songs) // (they know what their names suggest: no need to look again)
		f := musicLibFile{Root: root, Songs: l.songs}
		l.mu.Unlock()
		if keep {
			b, _ := json.Marshal(f)
			writeFileAtomic(musicLibPath(), string(b)+"\n", 0o644)
		}
		l.tell()
	}
	l.mu.Lock()
	l.total = len(read)
	l.mu.Unlock()
	put(len(read) == 0) // the songs are listed at once, by file name until their tags are read
	last := time.Now()
	for n, i := range read {
		l.mu.Lock()
		stop := l.again
		l.mu.Unlock()
		if stop {
			return
		}
		s := *songs[i]
		s.hints, s.hinted = nil, false
		readMusicTags(&s)
		songs[i] = &s
		l.mu.Lock()
		l.done = n + 1
		l.mu.Unlock()
		if n == len(read)-1 || time.Since(last) > 5*time.Second { // (kept as it goes, so a restart carries on)
			put(true)
			last = time.Now()
		}
	}
}

// walkMusic finds the songs under dir: 8 folders deep, no hidden folders, at most limit.
func walkMusic(dir string, limit int) []string {
	var found []string
	var walk func(d string, depth int)
	walk = func(d string, depth int) {
		ents, _ := os.ReadDir(d)
		for _, e := range ents {
			if len(found) >= limit {
				return
			}
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := filepath.Join(d, e.Name())
			if e.IsDir() {
				if depth < 8 {
					walk(p, depth+1)
				}
			} else if isAudio(e.Name()) {
				found = append(found, p)
			}
		}
	}
	walk(dir, 0)
	sort.Strings(found)
	return found
}

// readMusicTags asks ffprobe for the song's tags. If it can't be read the song stays listed by
// its file name, and isn't tried again until the file changes.
func readMusicTags(s *musicSong) {
	s.Tagged = true
	// low priority: on the Cardputer ffprobe takes 0.8 s of processor time just to start (about
	// 0.9 s a song), and the music playing meanwhile comes first
	cmd := []string{"ffprobe", "-v", "error", "-show_entries", "format=duration:format_tags:stream_tags",
		"-select_streams", "a:0", "-of", "json", s.Path}
	if _, err := exec.LookPath("nice"); err == nil {
		cmd = append([]string{"nice", "-n", "15"}, cmd...)
	}
	out, err := run(15*time.Second, cmd[0], cmd[1:]...)
	if err != nil && out == "" {
		return
	}
	parseMusicTags(s, out)
}

func parseMusicTags(s *musicSong, out string) {
	var f struct {
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			Tags map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if json.Unmarshal([]byte(out), &f) != nil {
		return
	}
	s.Dur, _ = strconv.ParseFloat(f.Format.Duration, 64)
	tags := map[string]string{}
	add := func(m map[string]string) { // names come in any case, and with or without the "_"
		for k, v := range m {
			k = strings.NewReplacer("_", "", " ", "", "-", "").Replace(strings.ToLower(k))
			v = strings.Join(strings.Fields(strings.ReplaceAll(v, "\x00", " ")), " ")
			if v != "" && tags[k] == "" {
				tags[k] = v
			}
		}
	}
	add(f.Format.Tags)
	for _, st := range f.Streams { // Ogg and Opus keep them with the sound
		add(st.Tags)
	}
	first := func(names ...string) string {
		for _, n := range names {
			if tags[n] != "" {
				return tags[n]
			}
		}
		return ""
	}
	s.Title, s.Album = first("title"), first("album")
	s.Artist, s.AlbumArtist = first("artist", "performer"), first("albumartist")
	s.Genre, s.Composer = first("genre"), first("composer")
	s.Year = tagYear(first("originaldate", "originalyear", "tory", "tdor"))
	if s.Year == 0 {
		s.Year = tagYear(first("date", "year", "tyer", "tdrc"))
	}
	s.Track, s.Disc = tagNumber(first("track", "tracknumber")), tagNumber(first("disc", "discnumber"))
}

var yearRE = regexp.MustCompile(`(?:^|\D)((?:1[89]|20)\d\d)(?:\D|$)`)

// tagYear finds the year in a date as people write them: 1999, 1999-05-04, 04/05/1999, 19990504.
func tagYear(v string) int {
	if len(v) == 8 {
		if n, err := strconv.Atoi(v); err == nil && n/10000 >= 1800 && n/10000 < 2100 {
			return n / 10000
		}
	}
	if m := yearRE.FindStringSubmatch(v); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// tagNumber reads "7" or "7/12".
func tagNumber(v string) int {
	v, _, _ = strings.Cut(v, "/")
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return max(0, n)
}

// ---- favourites and play counts ----

func (l *musicLibrary) stat(path string) musicStat {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats[path]
}

func (l *musicLibrary) allStats() map[string]musicStat {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := make(map[string]musicStat, len(l.stats))
	for k, v := range l.stats {
		m[k] = v
	}
	return m
}

func (l *musicLibrary) setStat(path string, f func(*musicStat)) musicStat {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.stats[path]
	f(&st)
	l.putStatLocked(path, st)
	l.saveStatsLocked()
	return st
}

func (l *musicLibrary) putStatLocked(path string, st musicStat) {
	if st == (musicStat{}) {
		delete(l.stats, path)
	} else {
		l.stats[path] = st
	}
}

func (l *musicLibrary) saveStatsLocked() {
	b, _ := json.Marshal(l.stats)
	writeFileAtomic(musicStatsPath(), string(b)+"\n", 0o644)
}

func (l *musicLibrary) countPlay(path string) {
	l.setStat(path, func(s *musicStat) { s.Plays++; s.Last = time.Now().Unix() })
}

// toggleFav adds the song to the favourites or takes it out, and says which.
func (l *musicLibrary) toggleFav(path string) bool {
	return l.setStat(path, func(s *musicStat) { s.Fav = !s.Fav }).Fav
}

// ---- sorting into groups ----

const (
	libArtists = iota
	libAlbums
	libGenres
	libYears
	libDecades
	libComposers
)

type musicGroup struct {
	Name    string
	Sub     string // the album's artist
	Unknown bool   // songs without this tag: listed last
	Songs   []*musicSong
	year    int
}

// musicSortName is how a name is sorted: any case, without a leading "The" or "A".
func musicSortName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	for _, p := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(s, p); ok && rest != "" {
			return rest
		}
	}
	return s
}

func lessName(a, b string) bool {
	if x, y := musicSortName(a), musicSortName(b); x != y {
		return x < y
	}
	return a < b
}

func sortByName(s []*musicSong) {
	sort.SliceStable(s, func(i, j int) bool { return lessName(s[i].name(), s[j].name()) })
}

// sortByAlbum: albums oldest first, each in track order.
func sortByAlbum(s []*musicSong) {
	sort.SliceStable(s, func(i, j int) bool {
		a, b := s[i], s[j]
		switch {
		case !strings.EqualFold(a.Album, b.Album) && (a.Album == "" || b.Album == ""):
			return b.Album == "" // songs without an album last
		case !strings.EqualFold(a.Album, b.Album) && a.Year != b.Year:
			return a.Year < b.Year
		case !strings.EqualFold(a.Album, b.Album):
			return lessName(a.Album, b.Album)
		case a.Disc != b.Disc:
			return a.Disc < b.Disc
		case a.Track != b.Track:
			return a.Track < b.Track
		}
		return lessName(a.name(), b.name())
	})
}

// albumKey tells albums with the same name apart: by the album's artist, or the folder when the
// songs don't say (so a compilation stays one album).
func albumKey(s *musicSong) string {
	by := strings.ToLower(s.AlbumArtist)
	if by == "" {
		by = filepath.Dir(s.Path)
	}
	return strings.ToLower(s.Album) + "\x00" + by
}

// groupSongs sorts songs into groups of one kind, in the order they're listed.
func groupSongs(songs []*musicSong, kind int) []*musicGroup {
	groups := map[string]*musicGroup{}
	var list []*musicGroup
	put := func(key, name string, s *musicSong) *musicGroup {
		g := groups[key]
		if g == nil {
			g = &musicGroup{Name: name}
			groups[key] = g
			list = append(list, g)
		}
		g.Songs = append(g.Songs, s)
		return g
	}
	text := func(v, unknown string, s *musicSong) {
		if v = strings.TrimSpace(v); v == "" {
			put("\x00", unknown, s).Unknown = true
			return
		}
		put(strings.ToLower(v), v, s)
	}
	for _, s := range songs {
		switch kind {
		case libArtists:
			text(s.by(), "Unknown artist", s)
		case libGenres: // worked out by resolveGenres; a song can be listed under more than one
			for _, g := range s.genres {
				text(g, "", s)
			}
			if len(s.genres) == 0 {
				text("", "Unknown genre", s)
			}
		case libComposers:
			seen := map[string]bool{}
			for _, one := range strings.Split(s.Composer, ";") {
				if one = strings.TrimSpace(one); one != "" && !seen[strings.ToLower(one)] {
					seen[strings.ToLower(one)] = true
					text(one, "", s)
				}
			}
			if len(seen) == 0 {
				text("", "Unknown composer", s)
			}
		case libAlbums:
			if s.Album == "" {
				put("\x00", "Unknown album", s).Unknown = true
				continue
			}
			g := put(albumKey(s), s.Album, s)
			switch by := s.by(); {
			case variousArtists(s.AlbumArtist):
				g.Sub = "Various artists"
			case len(g.Songs) == 1:
				g.Sub = by
			case !strings.EqualFold(g.Sub, by):
				g.Sub = "Various artists"
			}
		case libYears, libDecades:
			y := s.Year
			if y == 0 {
				put("\x00", "Unknown year", s).Unknown = true
				continue
			}
			name := strconv.Itoa(y)
			if kind == libDecades {
				y = y / 10 * 10
				name = strconv.Itoa(y) + "s"
			}
			put(name, name, s).year = y
		}
	}
	for _, g := range list {
		switch kind {
		case libYears, libDecades, libGenres, libComposers:
			sort.SliceStable(g.Songs, func(i, j int) bool { return lessName(g.Songs[i].by(), g.Songs[j].by()) })
			// within each artist, by album
			for i := 0; i < len(g.Songs); {
				j := i + 1
				for j < len(g.Songs) && strings.EqualFold(g.Songs[i].by(), g.Songs[j].by()) {
					j++
				}
				sortByAlbum(g.Songs[i:j])
				i = j
			}
		default:
			sortByAlbum(g.Songs)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		switch {
		case a.Unknown != b.Unknown:
			return b.Unknown
		case a.year != b.year:
			return a.year > b.year // newest first
		case musicSortName(a.Name) != musicSortName(b.Name):
			return lessName(a.Name, b.Name)
		}
		return lessName(a.Sub, b.Sub)
	})
	return list
}

const (
	smartFavourites = iota
	smartRecent
	smartAdded
	smartMost
)

const smartMax = 100

// smartSongs are the lists that make themselves.
func smartSongs(songs []*musicSong, stats map[string]musicStat, kind int) []*musicSong {
	var out []*musicSong
	for _, s := range songs {
		st := stats[s.Path]
		if kind == smartAdded || kind == smartFavourites && st.Fav || (kind == smartRecent || kind == smartMost) && st.Plays > 0 {
			out = append(out, s)
		}
	}
	sortByName(out)
	if kind == smartFavourites {
		return out
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := stats[out[i].Path], stats[out[j].Path]
		switch {
		case kind == smartAdded:
			return out[i].Mod > out[j].Mod
		case kind == smartMost && a.Plays != b.Plays:
			return a.Plays > b.Plays
		}
		return a.Last > b.Last
	})
	return out[:min(len(out), smartMax)]
}

// searchSongs finds the songs with every word of q in their title, artist or album.
func searchSongs(songs []*musicSong, q string) []*musicSong {
	words := strings.Fields(strings.ToLower(musicASCII(q)))
	var out []*musicSong
	if len(words) == 0 {
		return out
	}
next:
	for _, s := range songs {
		hay := strings.ToLower(musicASCII(strings.Join([]string{s.name(), s.Artist, s.AlbumArtist, s.Album}, " ")))
		for _, w := range words {
			if !strings.Contains(hay, w) {
				continue next
			}
		}
		out = append(out, s)
	}
	sortByName(out)
	return out
}
