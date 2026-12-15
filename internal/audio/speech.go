package audio

// Piece is a stretch of speech ready to transcribe.
type Piece struct {
	Start, End int64 // unix ms
	PCM        []int16
	Voiced     int // ms that sounded like speech
}

// Cutter finds speech by loudness and cuts it into pieces at pauses. It works
// on the audio's own clock (ms), so audio uploaded late lands at its real time.
type Cutter struct {
	MinRMS   float64 // never call quieter than this speech (default 300)
	Pause    int     // ms of quiet that ends a piece (default 800)
	MaxPiece int     // ms; a long piece is cut here (default 30000)
	MinVoice int     // ms of speech a piece needs to be kept (default 600)

	floor   float64
	cur     *Piece
	quietMs int
	nextAt  int64
}

const chunkMs = 20

func (c *Cutter) defaults() {
	if c.MinRMS == 0 {
		c.MinRMS = 300
	}
	if c.Pause == 0 {
		c.Pause = 800
	}
	if c.MaxPiece == 0 {
		c.MaxPiece = 30000
	}
	if c.MinVoice == 0 {
		c.MinVoice = 600
	}
}

// Add takes PCM starting at unix ms `at`. A jump in time ends the open piece.
func (c *Cutter) Add(at int64, pcm []int16) []Piece {
	c.defaults()
	var out []Piece
	if c.cur != nil && (at < c.nextAt-chunkMs || at > c.nextAt+1000) {
		out = append(out, c.end()...)
	}
	n := 16 * chunkMs
	for i := 0; i < len(pcm); i += n {
		j := i + n
		if j > len(pcm) {
			j = len(pcm)
		}
		chunk := pcm[i:j]
		t := at + int64(i/16)
		dur := (j - i) / 16
		lvl := RMS(chunk)
		if c.floor == 0 {
			c.floor = c.MinRMS / 3
		}
		voiced := lvl > c.MinRMS && lvl > c.floor*2.5
		if !voiced { // follow the room's noise slowly
			c.floor = c.floor*0.95 + lvl*0.05
		}
		if c.cur == nil {
			if !voiced {
				continue
			}
			c.cur = &Piece{Start: t}
			c.quietMs = 0
		}
		c.cur.PCM = append(c.cur.PCM, chunk...)
		c.cur.End = t + int64(dur)
		if voiced {
			c.cur.Voiced += dur
			c.quietMs = 0
		} else {
			c.quietMs += dur
		}
		if c.quietMs >= c.Pause || int(c.cur.End-c.cur.Start) >= c.MaxPiece {
			out = append(out, c.end()...)
		}
	}
	c.nextAt = at + int64(len(pcm)/16)
	return out
}

// Flush ends the open piece (end of an upload, or a long press).
func (c *Cutter) Flush() []Piece { return c.end() }

func (c *Cutter) end() []Piece {
	p := c.cur
	c.cur, c.quietMs = nil, 0
	if p == nil || p.Voiced < c.MinVoice {
		return nil
	}
	return []Piece{*p}
}
