package cp0

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// With an HDMI screen plugged in at start-up, fb0 can be that screen. The LCD must still be found,
// and its own line length used: fb0's scrambled the picture.
func TestLCDIsNotAlwaysFb0(t *testing.T) {
	dev, class := t.TempDir(), t.TempDir()
	fb := func(name, size, stride string) {
		os.MkdirAll(filepath.Join(class, name), 0o755)
		os.WriteFile(filepath.Join(class, name, "virtual_size"), []byte(size+"\n"), 0o644)
		os.WriteFile(filepath.Join(class, name, "stride"), []byte(stride+"\n"), 0o644)
		os.WriteFile(filepath.Join(dev, name), nil, 0o644)
	}
	fb("fb0", "1920,1080", "3840")
	fb("fb1", "320,170", "640")
	if p := lcdPath(dev, class); p != filepath.Join(dev, "fb1") || fbStride(p, class) != 640 {
		t.Errorf("by size: %s, stride %d", p, fbStride(p, class))
	}
	if runtime.GOOS != "windows" { // (links need a privilege there)
		if err := os.Symlink("fb1", filepath.Join(dev, "fb_lcd")); err != nil {
			t.Fatal(err)
		}
		p := lcdPath(dev, class)
		if filepath.Base(p) != "fb_lcd" || fbStride(p, class) != 640 {
			t.Errorf("through fb_lcd: %s, stride %d, want 640", p, fbStride(p, class))
		}
	}
	// nothing to go by, or nonsense: as before
	if p := lcdPath(t.TempDir(), t.TempDir()); filepath.Base(p) != "fb0" || fbStride(p, t.TempDir()) != W*2 {
		t.Errorf("fallback: %s", p)
	}
	fb("fb1", "320,170", "3")
	if s := fbStride(filepath.Join(dev, "fb1"), class); s != W*2 {
		t.Errorf("a stride shorter than a line: %d", s)
	}
}

func TestSetRaw(t *testing.T) {
	k := &Keys{ch: make(chan [2]int, 8), mods: map[int]bool{}, down: map[int]*held{}}
	var got []int
	k.SetRaw(func(code, val int) bool { got = append(got, code); return code == 30 })
	k.Inject(30, 1) // taken
	k.Inject(31, 1) // not
	k.Inject(0, 0)  // only wakes Poll: never asked about
	if len(got) != 2 || len(k.ch) != 2 {
		t.Errorf("asked about %v, %d left for Duo", got, len(k.ch))
	}
	k.SetRaw(nil)
	k.Inject(30, 1)
	if len(k.ch) != 3 {
		t.Error("with nobody listening every key is Duo's")
	}
	if r, ok := SymFor(71); !ok || r != '-' {
		t.Errorf("SymFor: %q %v", r, ok)
	}
}
