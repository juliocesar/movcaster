package main

import (
	"github.com/juliocesar/movcaster/internal/core"
	"github.com/juliocesar/movcaster/internal/nextep"
)

// sequence is the ordered run of casts the TUI's n/p keys and the on-end
// advance move through. It backs both playback modes: directory episode
// detection and an explicit playlist.
type sequence interface {
	// Current is the request to cast now.
	Current() core.CastRequest
	// Peek returns the request dir steps away (+1 next, -1 previous) without
	// moving; ok is false when there is nothing there.
	Peek(dir int) (req core.CastRequest, ok bool)
	// Move steps dir and reports whether it could; on false nothing changes.
	Move(dir int) bool
}

// episodes walks the same show's episodes in the current file's directory (see
// internal/nextep), carrying the subtitle/codec options forward.
type episodes struct{ cur core.CastRequest }

func newEpisodes(req core.CastRequest) *episodes { return &episodes{cur: req} }

func (e *episodes) Current() core.CastRequest { return e.cur }

func (e *episodes) Peek(dir int) (core.CastRequest, bool) {
	find := nextep.Find
	if dir < 0 {
		find = nextep.FindPrev
	}
	p, ok, _ := find(e.cur.File)
	if !ok {
		return core.CastRequest{}, false
	}
	r := e.cur
	r.File = p
	r.Subtitle.Sidecar = "" // sidecar is file-specific: let auto-detect re-find it
	return r, true
}

func (e *episodes) Move(dir int) bool {
	r, ok := e.Peek(dir)
	if ok {
		e.cur = r
	}
	return ok
}

// playlistSeq walks a fixed list of files by index, so a file listed twice
// is still two distinct positions.
type playlistSeq struct {
	base  core.CastRequest
	files []string
	i     int
}

// newPlaylistSeq starts at the first of files, which must be non-empty.
func newPlaylistSeq(base core.CastRequest, files []string) *playlistSeq {
	return &playlistSeq{base: base, files: files}
}

func (p *playlistSeq) at(i int) core.CastRequest {
	r := p.base
	r.File = p.files[i]
	r.Subtitle.Sidecar = "" // a sidecar applies only to a single file
	return r
}

func (p *playlistSeq) Current() core.CastRequest { return p.at(p.i) }

func (p *playlistSeq) Peek(dir int) (core.CastRequest, bool) {
	j := p.i + dir
	if j < 0 || j >= len(p.files) {
		return core.CastRequest{}, false
	}
	return p.at(j), true
}

func (p *playlistSeq) Move(dir int) bool {
	if _, ok := p.Peek(dir); !ok {
		return false
	}
	p.i += dir
	return true
}
