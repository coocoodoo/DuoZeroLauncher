package main

// Music picks up where it left off: the queue, the song, the place in it and the play order are
// kept on disk, so after Duo restarts (or the battery runs out) opening Music, or PLAY on the
// media keys, carries on from there.
//
// Two files in ~/.config/dslauncher: music-queue (JSON; written when the queue or its order
// changes) and music-pos (the song and the second; every 10 s while playing, and on every pause,
// song change and exit), so playing doesn't keep rewriting a long list.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	musicSaveEvery = 10 * time.Second
	musicCountAt   = 30 // seconds heard before a song counts as played
)

func musicQueuePath() string { return filepath.Join(filepath.Dir(configPath()), "music-queue") }
func musicPosPath() string   { return filepath.Join(filepath.Dir(configPath()), "music-pos") }

type musicQueueFile struct {
	Tracks []string `json:"tracks"`
	Order  []int    `json:"order"`
}

// saveQueueLocked keeps the queue and its play order.
func (p *musicPlayer) saveQueueLocked() {
	b, _ := json.Marshal(musicQueueFile{p.tracks, p.order})
	writeFileAtomic(musicQueuePath(), string(b)+"\n", 0o644)
	p.posSaved = ""
	p.savePosLocked()
}

// savePosLocked keeps the song and the place in it, if they changed.
func (p *musicPlayer) savePosLocked() {
	if p.cur >= len(p.tracks) {
		return
	}
	pos := p.posLocked()
	if p.meta.dur > 0 && pos > p.meta.dur-3 { // as good as over: from the start next time
		pos = 0
	}
	s := fmt.Sprintf("index=%d\npos=%.1f\npath=%s\n", p.cur, pos, p.tracks[p.cur])
	if s != p.posSaved && writeFileAtomic(musicPosPath(), s, 0o644) == nil {
		p.posSaved = s
	}
}

// restore loads the last queue, paused where it was. Songs that are gone are left out (and the
// place in a song only counts if that song is still there).
func (p *musicPlayer) restore() {
	var q musicQueueFile
	b, err := os.ReadFile(musicQueuePath())
	if err != nil || json.Unmarshal(b, &q) != nil || len(q.Tracks) == 0 {
		return
	}
	index, pos, path := 0, 0.0, ""
	if b, err := os.ReadFile(musicPosPath()); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			k, v, _ := strings.Cut(strings.TrimRight(l, "\r"), "=")
			switch k {
			case "index":
				index, _ = strconv.Atoi(v)
			case "pos":
				pos, _ = strconv.ParseFloat(v, 64)
			case "path":
				path = v
			}
		}
	}
	if index < 0 || index >= len(q.Tracks) || q.Tracks[index] != path { // the two files don't match
		index = 0
		for i, t := range q.Tracks {
			if t == path {
				index = i
			}
		}
	}
	found := q.Tracks[index] == path
	var keep []string
	now := make([]int, len(q.Tracks)) // old index -> new, -1 gone
	cur := -1
	for i, t := range q.Tracks {
		now[i] = -1
		if fi, err := os.Stat(t); err == nil && !fi.IsDir() {
			now[i] = len(keep)
			keep = append(keep, t)
		}
		if i >= index && cur < 0 && now[i] >= 0 { // that song, or the next one still there
			cur = now[i]
			found = found && i == index
		}
	}
	if len(keep) == 0 {
		return // an SD card that isn't in, say: the files stay for next time
	}
	if cur < 0 {
		cur, found = 0, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setTracks(keep)
	p.cur = cur
	if found && pos > 0 {
		p.start = pos
	}
	used := make([]bool, len(keep))
	for _, o := range q.Order {
		if o >= 0 && o < len(now) && now[o] >= 0 && !used[now[o]] {
			used[now[o]] = true
			p.order = append(p.order, now[o])
		}
	}
	p.restored = true
	p.ensureOrder() // (makes a new one if any song is missing from it)
	p.gen++
	p.changed = time.Now()
	go p.loadMeta(p.tracks[p.cur], p.gen)
}

// Resume plays the loaded song from where it was left, if nothing is playing or paused.
func (p *musicPlayer) Resume() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop == nil && len(p.tracks) > 0 {
		p.fails = 0
		p.playLocked(p.cur, p.start, false)
	}
}

// wasRestored: the queue is from before Duo started and hasn't been played since.
func (p *musicPlayer) wasRestored() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.restored
}

// keepPlace saves the place every so often while a song plays, and counts songs as played.
func (p *musicPlayer) keepPlace() {
	for {
		time.Sleep(musicSaveEvery)
		p.mu.Lock()
		if p.stop != nil && !p.paused.Load() {
			p.savePosLocked()
			if p.played.Load() >= musicCountAt*musBPS {
				p.countLocked()
			}
		}
		p.mu.Unlock()
	}
}

// countLocked counts the current song as played (once each time it plays).
func (p *musicPlayer) countLocked() {
	if p.counted || p.cur >= len(p.tracks) {
		return
	}
	p.counted = true
	p.lib.countPlay(p.tracks[p.cur])
}
