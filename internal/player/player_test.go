package player

import (
	"context"
	"testing"

	"github.com/sshcomet/handtune/internal/library"
)

func newTestPlayer(t *testing.T, n int) (*Player, []library.Track) {
	t.Helper()
	lib := library.New(&library.Demo{Count: n})
	if err := lib.Rescan(context.Background()); err != nil {
		t.Fatal(err)
	}
	return New(lib), lib.Tracks()
}

func TestPlayPauseResume(t *testing.T) {
	p, tr := newTestPlayer(t, 3)
	var events []State
	p.OnChange(func(s State) { events = append(events, s) })

	st, err := p.Play(tr[1].ID)
	if err != nil || !st.Playing || st.TrackID != tr[1].ID || st.SeekRev != 1 {
		t.Fatalf("play: %+v %v", st, err)
	}
	if st := p.Pause(); st.Playing {
		t.Fatal("still playing after pause")
	}
	before := len(events)
	p.Pause() // no-op must not notify
	if len(events) != before {
		t.Fatal("redundant pause notified listeners")
	}
	if st, _ := p.Resume(); !st.Playing || st.TrackID != tr[1].ID {
		t.Fatalf("resume: %+v", st)
	}
	if st, _ := p.Toggle(); st.Playing {
		t.Fatal("toggle should pause")
	}
	if _, err := p.Play("nope"); err != ErrUnknownTrack {
		t.Fatalf("want ErrUnknownTrack, got %v", err)
	}
	for i := 1; i < len(events); i++ {
		if events[i].Rev <= events[i-1].Rev {
			t.Fatal("Rev must strictly increase")
		}
	}
}

func TestResumeStartsFirstTrack(t *testing.T) {
	p, tr := newTestPlayer(t, 3)
	st, err := p.Toggle()
	if err != nil || !st.Playing || st.TrackID != tr[0].ID {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestEmptyLibrary(t *testing.T) {
	lib := library.New()
	_ = lib.Rescan(context.Background())
	p := New(lib)
	if _, err := p.Resume(); err != ErrNoTracks {
		t.Fatalf("want ErrNoTracks, got %v", err)
	}
	if _, err := p.Next(); err != ErrNoTracks {
		t.Fatalf("want ErrNoTracks, got %v", err)
	}
}

func TestNextPrevWrapAndRestart(t *testing.T) {
	p, tr := newTestPlayer(t, 3)
	_, _ = p.Play(tr[2].ID)
	if st, _ := p.Next(); st.TrackID != tr[0].ID {
		t.Fatalf("next should wrap: %s", st.TrackID)
	}
	if st, _ := p.Prev(); st.TrackID != tr[2].ID {
		t.Fatalf("prev should wrap: %s", st.TrackID)
	}
	p.Progress(tr[2].ID, 10, 45)
	st, _ := p.Prev() // >3s in: restart instead
	if st.TrackID != tr[2].ID || st.Position != 0 {
		t.Fatalf("prev past 3s should restart: %+v", st)
	}
}

func TestSeekClamps(t *testing.T) {
	p, tr := newTestPlayer(t, 2)
	_, _ = p.Play(tr[0].ID)
	p.Progress(tr[0].ID, 1, 40)
	if st := p.Seek(999); st.Position != 40 {
		t.Fatalf("clamp high: %v", st.Position)
	}
	if st := p.Seek(-5); st.Position != 0 {
		t.Fatalf("clamp low: %v", st.Position)
	}
}

func TestVolumeClamps(t *testing.T) {
	p, _ := newTestPlayer(t, 1)
	if st := p.SetVolume(5); st.Volume != 1 {
		t.Fatal(st.Volume)
	}
	if st := p.AdjustVolume(-2); st.Volume != 0 {
		t.Fatal(st.Volume)
	}
	if st := p.AdjustVolume(0.25); st.Volume != 0.25 {
		t.Fatal(st.Volume)
	}
}

func TestEndedAdvancesOnlyOnce(t *testing.T) {
	p, tr := newTestPlayer(t, 3)
	_, _ = p.Play(tr[0].ID)
	if st, _ := p.Ended(tr[0].ID); st.TrackID != tr[1].ID {
		t.Fatalf("first ended should advance: %s", st.TrackID)
	}
	// A second UI reports the same (now stale) track ending: ignored.
	if st, _ := p.Ended(tr[0].ID); st.TrackID != tr[1].ID {
		t.Fatalf("stale ended must not skip: %s", st.TrackID)
	}
}

func TestProgressIgnoresStaleAndBadValues(t *testing.T) {
	p, tr := newTestPlayer(t, 2)
	_, _ = p.Play(tr[0].ID)
	p.Progress(tr[1].ID, 30, 40) // not current
	if p.State().Position != 0 {
		t.Fatal("stale progress applied")
	}
	nan := 0.0
	nan = nan / nan
	p.Progress(tr[0].ID, nan, 10)
	p.Progress(tr[0].ID, -1, 10)
	if p.State().Position != 0 {
		t.Fatal("bad progress applied")
	}
	p.Progress(tr[0].ID, 12, 44)
	if st := p.State(); st.Position != 12 || st.Duration != 44 {
		t.Fatalf("%+v", st)
	}
}
