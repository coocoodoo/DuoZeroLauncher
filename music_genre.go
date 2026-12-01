package main

// Genres for Music's library. Tags alone sort badly: many songs have no genre, or a
// YouTube category like "Music" or "People & Blogs", or "Dubstep", "DUBSTEP" and
// "Dub Step". So a song's genres are, in this order:
//
//  1. what the user chose (G; kept in music-stats.json, the files aren't changed)
//  2. its tag, without what isn't a genre, and with the spellings of one genre made the same
//  3. unless turned off (Settings > Music > Guess missing genres): the genre most of its album
//     has, else genres named in its title, artist, album or file name, by words that hardly
//     ever mean anything else
//
// A guess is never written anywhere, so a better tag or a choice replaces it.

import (
	"dslauncher/cp0"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// where a song's genres come from
const (
	genreNone = iota
	genreChosen
	genreTag
	genreAlbum
	genreWords
)

var genreFromText = map[int]string{
	genreNone: "none yet", genreChosen: "your choice", genreTag: "from the song's tag",
	genreAlbum: "guessed from its album", genreWords: "guessed from its name",
}

// genreKey is a genre without what differs between spellings: case, spaces and punctuation.
func genreKey(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "&", "and")
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, s)
}

// genreNames are the names for spellings that aren't just another case or spacing. Both sides
// of a pair written here can be found by genreKey.
var genreNames = func() map[string]string {
	m := map[string]string{}
	for name, others := range map[string]string{
		"Hip-Hop/Rap": "hip hop|rap|hip hop rap|rap hip hop|hip hop and rap|rap and hip hop",
		"R&B":         "rnb|r and b|r n b|rhythm and blues|r&b soul|rnb soul|contemporary r&b",
		"Drum & Bass": "dnb|d&b|drum n bass|drum and bass",
		"EDM":         "edm|electronic dance music",
		"IDM":         "idm|intelligent dance music",
		"Electronic":  "electronica|electronic music",
		"Alternative": "alternative rock|alt rock|altern rock",
		"Pop":         "pop music",
		"Dubstep":     "dub step",
		"K-Pop":       "kpop|korean pop",
		"J-Pop":       "jpop|japanese pop",
		"Lo-Fi":       "lofi|lo fi hip hop|lofi hip hop|chillhop",
		"Chiptune":    "chip tune|chiptunes|chip music|8 bit|8bit music",
		"Soundtrack":  "ost|original soundtrack|film score|movie soundtrack|soundtracks|score",
		"Game Music":  "video game music|vgm|game soundtrack|video game|video games|game",
		"Hardtekk":    "hardtek|hard tekk",
		"Vocaloid":    "vocaloid music",
		"Latin":       "latin music|latino|musica latina|música latina",
		"Reggaeton":   "reggaetón",
		"Classical":   "classic music",
		"World":       "world music",
		"Folk":        "folk music",

		"Singer/Songwriter":      "singer songwriter",
		"Folk, World, & Country": "folk world and country",
	} {
		m[genreKey(name)] = name
		for _, o := range strings.Split(others, "|") {
			m[genreKey(o)] = name
		}
	}
	return m
}()

// notGenres are YouTube's categories (downloaders write them as the genre) and words for "none".
var notGenres = func() map[string]bool {
	m := map[string]bool{}
	for _, s := range []string{"Music", "People & Blogs", "Gaming", "Entertainment", "Film & Animation",
		"Autos & Vehicles", "Pets & Animals", "Sports", "Travel & Events", "News & Politics", "Howto & Style",
		"How-to & Style", "Education", "Science & Technology", "Nonprofits & Activism", "Shows", "Trailers",
		"Other", "Others", "Unknown", "Unknown genre", "None", "No genre", "Genre", "Undefined", "Misc",
		"Miscellaneous", "N/A", "Not available", "Default", "Various", "Unclassified", "YouTube"} {
		m[genreKey(s)] = true
	}
	return m
}()

// tidyGenre is one genre's name as it's listed.
func tidyGenre(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if n, ok := genreNames[genreKey(s)]; ok {
		return n
	}
	upper, lower := s == strings.ToUpper(s), s == strings.ToLower(s)
	if !upper && !lower {
		return s
	}
	words := strings.Fields(s)
	for i, w := range words {
		if upper && utf8.RuneCountInString(w) <= 3 { // UK, EBM
			continue
		}
		r, n := utf8.DecodeRuneInString(w)
		words[i] = string(unicode.ToUpper(r)) + strings.ToLower(w[n:])
	}
	return strings.Join(words, " ")
}

// splitGenres reads a tag: "Rock; Blues" and "Rock/Blues" are two genres, "Hip-Hop/Rap" is one.
func splitGenres(tag string) []string {
	if n, ok := genreNames[genreKey(tag)]; ok {
		return []string{n}
	}
	var out []string
	seen := map[string]bool{}
	var take func(s, seps string)
	take = func(s, seps string) {
		// first by ";", so that "Hip-Hop/Rap; Pop" keeps its first one whole
		if _, known := genreNames[genreKey(s)]; !known && seps != "" && strings.ContainsAny(s, seps[:1]) {
			for _, part := range strings.Split(s, seps[:1]) {
				take(part, seps)
			}
			return
		} else if !known && seps != "" {
			take(s, seps[1:])
			return
		}
		k := genreKey(s)
		if k == "" || notGenres[k] || strings.Trim(k, "0123456789") == "" {
			return
		}
		if name := tidyGenre(s); !seen[genreKey(name)] {
			seen[genreKey(name)] = true
			out = append(out, name)
		}
	}
	take(strings.ReplaceAll(tag, "\x00", ";"), ";|\\,/")
	return out
}

// genreWordList: words that name a genre wherever they're found. Left out on purpose: rock, pop,
// metal, blues, jazz, funk, soul, trap, house... They are in too many titles and names.
var genreWordList = []struct{ name, words string }{
	{"Vocaloid", "vocaloid|hatsune miku|kasane teto|megurine luka|kagamine rin|kagamine len|初音ミク|重音テト|ボカロ|鏡音リン|鏡音レン|巡音ルカ"},
	{"Dubstep", "dubstep|dub step"},
	{"Riddim", "riddim"},
	{"Drumstep", "drumstep"},
	{"Drum & Bass", "drum and bass|drum & bass|drum n bass|dnb"},
	{"Phonk", "phonk"},
	{"Hardtekk", "hardtekk|hardtek"},
	{"Jumpstyle", "jumpstyle"},
	{"Hardstyle", "hardstyle"},
	{"Breakcore", "breakcore"},
	{"Nightcore", "nightcore"},
	{"Synthwave", "synthwave|retrowave"},
	{"Vaporwave", "vaporwave"},
	{"Cyberpunk", "cyberpunk"},
	{"Chiptune", "chiptune|8-bit|8bit|8 bit"},
	{"Lo-Fi", "lofi|lo-fi"},
	{"Techno", "techno"},
	{"Eurobeat", "eurobeat"},
	{"K-Pop", "k-pop|kpop"},
	{"J-Pop", "j-pop|jpop"},
	{"Bolero", "bolero|boleros"},
	{"Bachata", "bachata|bachatas"},
	{"Merengue", "merengue|merengues"},
	{"Cumbia", "cumbia|cumbias"},
	{"Salsa", "salsa"},
	{"Reggaeton", "reggaeton|reggaetón|dembow"},
	{"Corridos", "corrido|corridos"},
	{"Bossa Nova", "bossa nova"},
	{"Soundtrack", "soundtrack|ost"},
}

const genreWordsMax = 2

// hasWord finds w in s (both lower case), not inside a longer word. Japanese has no spaces, so
// there it may be anywhere.
func hasWord(s, w string) bool {
	plain := func(r rune) bool { return r < 0x2000 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }
	for at := 0; ; {
		i := strings.Index(s[at:], w)
		if i < 0 {
			return false
		}
		i += at
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+len(w):])
		first, _ := utf8.DecodeRuneInString(w)
		if !plain(first) || !plain(before) && !plain(after) {
			return true
		}
		at = i + len(w)
	}
}

// genreFromWords finds genres named in the song's title, artists, album or file name.
func genreFromWords(s *musicSong) []string {
	text := strings.ToLower(strings.Join([]string{s.Title, s.Artist, s.AlbumArtist, s.Album,
		strings.TrimSuffix(filepath.Base(s.Path), filepath.Ext(s.Path))}, " \n "))
	text = strings.ReplaceAll(text, "_", " ")
	var out []string
next:
	for _, g := range genreWordList {
		for _, w := range strings.Split(g.words, "|") {
			if hasWord(text, w) {
				if out = append(out, g.name); len(out) == genreWordsMax {
					return out
				}
				continue next
			}
		}
	}
	return out
}

// resolveGenres works out every song's genres. It returns new songs (listed ones never change).
func resolveGenres(songs []*musicSong, stats map[string]musicStat, guess bool) []*musicSong {
	out := make([]*musicSong, len(songs))
	album := func(s *musicSong) string {
		if s.Album == "" {
			return ""
		}
		return strings.ToLower(s.Album) + "\x00" + filepath.Dir(s.Path)
	}
	type tally struct {
		songs int
		count map[string]int
	}
	albums := map[string]*tally{}
	for i, old := range songs {
		s := *old
		s.genres, s.genreFrom = nil, genreNone
		if c := strings.TrimSpace(stats[s.Path].Genre); c != "" {
			s.genres, s.genreFrom = []string{tidyGenre(c)}, genreChosen
		} else if g := splitGenres(s.Genre); len(g) > 0 {
			s.genres, s.genreFrom = g, genreTag
		}
		out[i] = &s
		if key := album(&s); key != "" && len(s.genres) > 0 {
			t := albums[key]
			if t == nil {
				t = &tally{count: map[string]int{}}
				albums[key] = t
			}
			t.songs++
			for _, g := range s.genres {
				t.count[genreKey(g)]++
			}
		}
	}
	// one spelling for each genre: the commonest
	spelt := map[string]map[string]int{}
	for _, s := range out {
		for _, g := range s.genres {
			k := genreKey(g)
			if spelt[k] == nil {
				spelt[k] = map[string]int{}
			}
			spelt[k][g]++
		}
	}
	name := map[string]string{}
	for k, forms := range spelt {
		for f, n := range forms {
			if best := name[k]; best == "" || n > forms[best] || n == forms[best] && f < best {
				name[k] = f
			}
		}
	}
	for _, s := range out {
		for i, g := range s.genres {
			s.genres[i] = name[genreKey(g)]
		}
		if len(s.genres) > 0 || !guess {
			continue
		}
		if t := albums[album(s)]; t != nil && t.songs >= 2 {
			best := ""
			for k, n := range t.count {
				if best == "" || n > t.count[best] || n == t.count[best] && k < best {
					best = k
				}
			}
			if t.count[best]*10 >= t.songs*6 { // most of the album agrees
				s.genres, s.genreFrom = []string{name[best]}, genreAlbum
				continue
			}
		}
		if !s.hinted { // (kept with the song: it only depends on its tags)
			s.hints, s.hinted = genreFromWords(s), true
		}
		for _, h := range s.hints {
			if n := name[genreKey(h)]; n != "" {
				h = n
			}
			s.genres = append(s.genres, h)
			s.genreFrom = genreWords
		}
	}
	return out
}

// resolveLocked works out the genres again and lists the songs with them.
func (l *musicLibrary) resolveLocked(songs []*musicSong) {
	l.songs = resolveGenres(songs, l.stats, l.guess)
	l.byPath = make(map[string]*musicSong, len(l.songs))
	for _, s := range l.songs {
		l.byPath[s.Path] = s
	}
	l.rev++
}

// setGuess turns guessing missing genres on or off.
func (l *musicLibrary) setGuess(on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	if l.guess != on {
		l.guess = on
		l.resolveLocked(l.songs)
	}
}

func (l *musicLibrary) guessing() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.guess }

// setGenre makes genre the choice for these songs ("" goes back to tags and guesses).
func (l *musicLibrary) setGenre(paths []string, genre string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.loadLocked()
	if genre = strings.TrimSpace(genre); genre != "" {
		genre = tidyGenre(genre)
	}
	for _, p := range paths {
		st := l.stats[p]
		st.Genre = genre
		l.putStatLocked(p, st)
	}
	l.saveStatsLocked()
	l.resolveLocked(l.songs)
}

// ---- choosing a genre ----

// pickGenre asks for the genre of some songs. what says which ("This song", an artist...).
func pickGenre(a *App, songs []*musicSong, what string) {
	if len(songs) == 0 {
		a.notify("No songs here", true)
		return
	}
	lib := a.musicPlayer().lib
	all, _, _, _, _ := lib.all()
	paths := songPaths(songs)
	l := page("SET GENRE", artMusic)
	apply := func(a *App, genre string) {
		lib.setGenre(paths, genre)
		if a.musicLib != nil {
			a.musicLib.page().stale = true
		}
		switch {
		case genre == "":
			a.notify("Back to automatic", false)
		case len(paths) == 1:
			a.notify("Genre: "+musicASCII(tidyGenre(genre)), false)
		default:
			a.notify(songCount(len(paths))+": "+musicASCII(tidyGenre(genre)), false)
		}
		a.dirty = true
	}
	// what they have now
	now, from, chosen := "", -1, false
	for i, p := range paths {
		s := lib.song(p)
		if s == nil {
			continue
		}
		g := strings.Join(s.genres, ", ")
		chosen = chosen || s.genreFrom == genreChosen
		if i == 0 {
			now, from = g, s.genreFrom
		} else if g != now || s.genreFrom != from {
			now, from = "different ones", -1
		}
	}
	if from == genreNone {
		now = "none yet"
	}
	l.Rows = append(l.Rows, &Row{Label: what, Value: musicASCII(now)})
	for _, g := range groupSongs(all, libGenres) {
		g := g
		if g.Unknown {
			continue
		}
		if g.Name == now {
			l.Sel = len(l.Rows)
		}
		l.Rows = append(l.Rows, &Row{Label: musicASCII(g.Name), Kind: rowAction, Value: songCount(len(g.Songs)), Do: func(a *App, r *Row) {
			a.pop()
			apply(a, g.Name)
		}})
	}
	l.Rows = append(l.Rows, &Row{Label: "Type a new one", Kind: rowLink, Do: func(a *App, r *Row) {
		a.pop()
		a.push(newInput("NEW GENRE", "Genre", "", 30, false, func(s string) {
			if strings.TrimSpace(s) != "" {
				apply(a, s)
			}
		}))
	}})
	if chosen {
		l.Rows = append(l.Rows, &Row{Label: "Automatic", Kind: rowAction, Value: "UNDO YOUR CHOICE", Do: func(a *App, r *Row) {
			a.pop()
			apply(a, "")
		}})
	}
	l.Sel = max(l.Sel, min(1, len(l.Rows)-1))
	l.Footer = "Your music files aren't changed"
	if t, ok := genreFromText[from]; ok && from != genreNone {
		l.Footer = "Now: " + t
	}
	a.snd.Play("modal")
	a.push(l)
}

// genreKeyPressed is G on a library row: a song, or every song in a group.
func (v *MusicLib) genreKeyPressed(a *App, r libRow) {
	switch {
	case r.song != nil:
		pickGenre(a, []*musicSong{r.song}, "This song")
	case len(v.pages) > 1 && len(r.songs) > 0: // (not on the first page: "Songs" is all of them)
		pickGenre(a, r.songs, "These "+songCount(len(r.songs)))
	default:
		a.snd.Play("bump")
	}
}

// genrePage is one genre: play it, look at it by artist or album, or go through its songs.
func genrePage(v *MusicLib, name string, pick func([]*musicSong) []*musicSong) *libPage {
	return &libPage{title: name, empty: "No songs in this genre now", build: func(a *App, all []*musicSong) []libRow {
		songs := pick(all)
		rows := libPlayRows(songs)
		for _, k := range []struct {
			name string
			kind int
		}{{"Artists", libArtists}, {"Albums", libAlbums}} {
			if n := knownGroups(groupSongs(songs, k.kind)); n > 1 {
				rows = append(rows, libRow{label: k.name, sub: itoa(n), art: artQueue, more: true,
					open: func(a *App) { v.push(a, groupsPage(v, k.name, k.kind, pick)) }})
			}
		}
		if len(songs) > 0 {
			label := "Change genre"
			if len(songs[0].genres) == 0 {
				label = "Set genre"
			}
			rows = append(rows, libRow{label: label, keycap: "G", art: artGear, songs: songs,
				open: func(a *App) { pickGenre(a, songs, "These "+songCount(len(songs))) }})
		}
		return append(rows, songRows(songs)...)
	}}
}

// ---- the way back ----

// backArrow is bigger and bolder than the key bar's: it has to be seen at once.
var backArrow = []string{
	"....##",
	"...###",
	"..####",
	".#####",
	"######",
	".#####",
	"..####",
	"...###",
	"....##",
}

const backNudge = 1.1 // seconds the arrow moves for when a page opens

// backTitle is pageTitle for a page you go back from with the left arrow: a key with the arrow
// and where it goes, then the title. For t seconds after opening under backNudge the arrow
// moves, to show which way. It returns where the key ends, for taps.
func backTitle(a *App, to, title string, t float64) int {
	g := a.g
	g.dsGrid(0, barH, W, 132-barH)
	g.dsBar(0, 0, W, barH, a.theme())
	end := drawStatus(a, W-3, 3, inkOn(a.theme()))
	const x = 2
	to = fit(to, 84, 1, false)
	w := 17 + textW(to, 1, false) + 5
	g.dsButton(x, 1, w, 14, cButton, false)
	g.glyph(x+9-backShift(t), 8, backArrow, 1, cText)
	g.text(x+17, 4, to, cText, 1, false)
	tx := x + w + 6
	g.text(tx, 4, fit(title, end-tx-4, 1, false), inkOn(a.theme()), 1, false)
	return x + w
}

// backShift is how far left the arrow is, in px: two nudges.
func backShift(t float64) int {
	if t < 0 || t >= backNudge {
		return 0
	}
	if p := t / backNudge * 2; p-float64(int(p)) < 0.5 {
		return 2
	}
	return 0
}

// isLeft: the left arrow, the way back on pages with backTitle.
func isLeft(k cp0.Key) bool { return k.Name == "LEFT" || k.Name == "BACKSPACE" }
