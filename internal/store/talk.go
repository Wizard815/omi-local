package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"math"
	"strings"
)

// ---- devices ----

type Device struct {
	ID        string `json:"id"`
	Person    int64  `json:"person"`
	Name      string `json:"name"`
	Model     string `json:"model"`
	Firmware  string `json:"firmware"`
	Codec     int    `json:"codec"`
	Battery   int    `json:"battery"`
	LastSeen  int64  `json:"last_seen"`
	LastAudio int64  `json:"last_audio"`
}

// SeeDevice records that a device spoke; it belongs to the key's person and
// can't move to another person by itself.
func (d *DB) SeeDevice(ctx context.Context, dev Device) error {
	var owner int64
	err := d.QueryRowContext(ctx, `SELECT person FROM devices WHERE id=?`, dev.ID).Scan(&owner)
	if err == nil && owner != dev.Person {
		return errors.New("this pendant belongs to someone else; remove it there first")
	}
	_, err = d.ExecContext(ctx, `INSERT INTO devices(id, person, name, model, firmware, codec, battery, last_seen)
VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 name=CASE WHEN excluded.name<>'' THEN excluded.name ELSE name END,
 model=CASE WHEN excluded.model<>'' THEN excluded.model ELSE model END,
 firmware=CASE WHEN excluded.firmware<>'' THEN excluded.firmware ELSE firmware END,
 codec=CASE WHEN excluded.codec>0 THEN excluded.codec ELSE codec END,
 battery=CASE WHEN excluded.battery>=0 THEN excluded.battery ELSE battery END,
 last_seen=excluded.last_seen`,
		dev.ID, dev.Person, dev.Name, dev.Model, dev.Firmware, dev.Codec, dev.Battery, now())
	return err
}

func (d *DB) SetLastAudio(ctx context.Context, id string, at int64) {
	d.ExecContext(ctx, `UPDATE devices SET last_audio=MAX(last_audio, ?) WHERE id=?`, at, id)
}

func (d *DB) Devices(ctx context.Context, person int64) ([]Device, error) {
	q, args := `SELECT id, person, name, model, firmware, codec, battery, last_seen, last_audio FROM devices`, []any{}
	if person > 0 {
		q += ` WHERE person=?`
		args = append(args, person)
	}
	rows, err := d.QueryContext(ctx, q+` ORDER BY last_seen DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var v Device
		if err := rows.Scan(&v.ID, &v.Person, &v.Name, &v.Model, &v.Firmware, &v.Codec, &v.Battery, &v.LastSeen, &v.LastAudio); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (d *DB) DropDevice(ctx context.Context, id string, person int64) error {
	q, args := `DELETE FROM devices WHERE id=?`, []any{id}
	if person > 0 {
		q += ` AND person=?`
		args = append(args, person)
	}
	_, err := d.ExecContext(ctx, q, args...)
	return err
}

// SeenBatch reports whether a batch was already taken (a phone retry), and
// marks it taken if not.
func (d *DB) SeenBatch(ctx context.Context, device string, seq int64) (bool, error) {
	r, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO batches(device, seq, at) VALUES(?,?,?)`, device, seq, now())
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 0, nil
}

// ---- conversations ----

type Conversation struct {
	ID      int64     `json:"id"`
	Person  int64     `json:"person"`
	Start   int64     `json:"start"`
	End     int64     `json:"end"`
	Touched int64     `json:"-"`
	Status  string    `json:"status"`
	Title   string    `json:"title"`
	Summary string    `json:"summary"`
	Tags    string    `json:"-"`
	Why     string    `json:"why,omitempty"`
	Vec     []float32 `json:"-"`
	Mark    int64     `json:"mark,omitempty"`    // marked with a tap: kept out of the day summary
	Ignored int       `json:"ignored,omitempty"` // 1 = "not about me", 2 = set aside by Only mine
}

const convCols = `id, person, start, end, touched, status, title, summary, tags, why, vec, mark, ignored`

func scanConv(r interface{ Scan(...any) error }) (Conversation, error) {
	var c Conversation
	var vec []byte
	err := r.Scan(&c.ID, &c.Person, &c.Start, &c.End, &c.Touched, &c.Status, &c.Title, &c.Summary, &c.Tags, &c.Why, &vec, &c.Mark, &c.Ignored)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	c.Vec = Unvec(vec)
	return c, err
}

// PlaceSegment puts a piece of text into the person's conversation that is
// within `quiet` ms of it, or starts a new one. Late uploads land at their
// real time; a finished conversation that gets new text is summarized again.
func (d *DB) PlaceSegment(ctx context.Context, person int64, device string, start, end int64, text, audio string, pending bool, quiet int64) (int64, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	var status string
	// A piece said while a mark was on goes to that mark's conversation,
	// whatever the gap; other pieces join only unmarked conversations.
	var mark int64
	tx.QueryRowContext(ctx, `SELECT id FROM marks WHERE person=? AND start<=? AND (end=0 OR end>=?) ORDER BY start DESC LIMIT 1`,
		person, start, start).Scan(&mark)
	if mark > 0 {
		err = tx.QueryRowContext(ctx, `SELECT id, status FROM conversations WHERE person=? AND mark=? LIMIT 1`, person, mark).Scan(&id, &status)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id, status FROM conversations WHERE person=? AND mark=0 AND start<=? AND end>=?
 ORDER BY ABS(end-?) LIMIT 1`, person, end+quiet, start-quiet, start).Scan(&id, &status)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		r, err := tx.ExecContext(ctx, `INSERT INTO conversations(person, start, end, touched, mark) VALUES(?,?,?,?,?)`, person, start, end, now(), mark)
		if err != nil {
			return 0, err
		}
		id, _ = r.LastInsertId()
	case err != nil:
		return 0, err
	default:
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET start=MIN(start,?), end=MAX(end,?), touched=?, status='open' WHERE id=?`,
			start, end, now(), id); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO segments(conversation, person, device, start, end, text, audio, pending) VALUES(?,?,?,?,?,?,?,?)`,
		id, person, device, start, end, text, audio, pending); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

type Mark struct {
	ID    int64 `json:"id"`
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// OpenMark is the person's mark that is still going, if any.
func (d *DB) OpenMark(ctx context.Context, person int64) (Mark, error) {
	var m Mark
	err := d.QueryRowContext(ctx, `SELECT id, start, end FROM marks WHERE person=? AND end=0 ORDER BY id DESC LIMIT 1`, person).Scan(&m.ID, &m.Start, &m.End)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

func (d *DB) StartMark(ctx context.Context, person, at int64) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO marks(person, start) VALUES(?,?)`, person, at)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (d *DB) EndMark(ctx context.Context, person, id, at int64) error {
	_, err := d.ExecContext(ctx, `UPDATE marks SET end=? WHERE id=? AND person=? AND end=0`, at, id, person)
	return err
}

// DueToClose lists open conversations whose last piece came in before
// `touchedBefore` (wall ms) and whose audio ended before `endBefore`.
func (d *DB) DueToClose(ctx context.Context, touchedBefore, endBefore int64) ([]Conversation, error) {
	return d.convs(ctx, `WHERE status='open' AND touched<? AND end<?`, touchedBefore, endBefore)
}

// OpenFor lists a person's open conversations (a long press closes them).
func (d *DB) OpenFor(ctx context.Context, person int64) ([]Conversation, error) {
	return d.convs(ctx, `WHERE status='open' AND person=?`, person)
}

func (d *DB) WaitingSummary(ctx context.Context) ([]Conversation, error) {
	return d.convs(ctx, `WHERE status='closed' AND NOT EXISTS (SELECT 1 FROM segments s WHERE s.conversation=conversations.id AND s.pending=1) ORDER BY end LIMIT 20`)
}

// PendingSegments are pieces Argos couldn't write down yet, oldest first.
func (d *DB) PendingSegments(ctx context.Context, limit int) ([]Segment, error) {
	return d.segs(ctx, `WHERE pending=1 AND audio<>'' ORDER BY id LIMIT ?`, limit)
}

// Rewritten saves a retried piece's text; a finished conversation gets
// summarized again.
func (d *DB) Rewritten(ctx context.Context, s Segment, text string) error {
	if text == "" {
		if _, err := d.ExecContext(ctx, `DELETE FROM segments WHERE id=?`, s.ID); err != nil {
			return err
		}
	} else if _, err := d.ExecContext(ctx, `UPDATE segments SET text=?, pending=0 WHERE id=?`, text, s.ID); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `UPDATE conversations SET status='closed' WHERE id=? AND status IN ('done','failed')`, s.Conversation)
	return err
}

func (d *DB) convs(ctx context.Context, where string, args ...any) ([]Conversation, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+convCols+` FROM conversations `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConv(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) SetStatus(ctx context.Context, id int64, status, why string) error {
	_, err := d.ExecContext(ctx, `UPDATE conversations SET status=?, why=? WHERE id=?`, status, why, id)
	return err
}

// Summarized saves a conversation's summary unless new text came in since
// `asOf` (then it stays closed and is summarized again).
func (d *DB) Summarized(ctx context.Context, id int64, asOf int64, title, summary, tags string, vec []float32) (bool, error) {
	r, err := d.ExecContext(ctx, `UPDATE conversations SET status='done', why='', title=?, summary=?, tags=?, vec=? WHERE id=? AND touched<=? AND status='closed'`,
		title, summary, tags, Vec(vec), id, asOf)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

func (d *DB) Conversation(ctx context.Context, id, person int64) (Conversation, error) {
	q, args := `SELECT `+convCols+` FROM conversations WHERE id=?`, []any{id}
	if person > 0 {
		q += ` AND person=?`
		args = append(args, person)
	}
	return scanConv(d.QueryRowContext(ctx, q, args...))
}

// Conversations lists a person's conversations between two times, newest first.
func (d *DB) Conversations(ctx context.Context, person, from, to int64, limit int) ([]Conversation, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return d.convs(ctx, `WHERE person=? AND end>=? AND start<? ORDER BY start DESC LIMIT ?`, person, from, to, limit)
}

func (d *DB) DeleteConversation(ctx context.Context, id, person int64) ([]string, error) {
	c, err := d.Conversation(ctx, id, person)
	if err != nil {
		return nil, err
	}
	segs, err := d.Segments(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, s := range segs {
		if s.Audio != "" {
			files = append(files, s.Audio)
		}
	}
	for _, q := range []string{`DELETE FROM segments WHERE conversation=?`, `DELETE FROM memories WHERE conversation=?`,
		`DELETE FROM actions WHERE conversation=?`, `DELETE FROM conversations WHERE id=?`} {
		if _, err := d.ExecContext(ctx, q, c.ID); err != nil {
			return nil, err
		}
	}
	return files, nil
}

type Segment struct {
	ID           int64  `json:"id"`
	Conversation int64  `json:"conversation"`
	Person       int64  `json:"-"`
	Device       string `json:"device"`
	Start        int64  `json:"start"`
	End          int64  `json:"end"`
	Text         string `json:"text"`
	Audio        string `json:"-"`
	Voice        int64  `json:"voice,omitempty"`
	Hidden       bool   `json:"hidden,omitempty"` // left out of summaries and search
}

func (d *DB) Segments(ctx context.Context, conv int64) ([]Segment, error) {
	return d.segs(ctx, `WHERE conversation=? ORDER BY start`, conv)
}

// Recent lists a person's newest pieces of text (the live view).
func (d *DB) Recent(ctx context.Context, person, after int64, limit int) ([]Segment, error) {
	return d.segs(ctx, `WHERE person=? AND id>? ORDER BY id DESC LIMIT ?`, person, after, limit)
}

// Between lists a person's pieces in a time window (an ask's question).
func (d *DB) Between(ctx context.Context, person, from, to int64) ([]Segment, error) {
	return d.segs(ctx, `WHERE person=? AND end>? AND start<? ORDER BY start`, person, from, to)
}

func (d *DB) segs(ctx context.Context, where string, args ...any) ([]Segment, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, conversation, person, device, start, end, text, audio, voice, hidden FROM segments `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Segment
	for rows.Next() {
		var s Segment
		if err := rows.Scan(&s.ID, &s.Conversation, &s.Person, &s.Device, &s.Start, &s.End, &s.Text, &s.Audio, &s.Voice, &s.Hidden); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// OldAudio lists audio files from before a time, for clean-up.
func (d *DB) OldAudio(ctx context.Context, before int64, person int64) ([]Segment, error) {
	return d.segs(ctx, `WHERE audio<>'' AND pending=0 AND end<? AND person=?`, before, person)
}

func (d *DB) ForgetAudio(ctx context.Context, id int64) {
	d.ExecContext(ctx, `UPDATE segments SET audio='' WHERE id=?`, id)
}

// Hit is a search result: a piece of text and its conversation.
type Hit struct {
	Conversation int64   `json:"conversation"`
	Title        string  `json:"title"`
	Start        int64   `json:"start"`
	Text         string  `json:"text"`
	Score        float64 `json:"score"`
}

// SearchWords finds a person's pieces by words (FTS5).
func (d *DB) SearchWords(ctx context.Context, person int64, q string, limit int) ([]Hit, error) {
	q = ftsQuery(q)
	if q == "" {
		return nil, nil
	}
	rows, err := d.QueryContext(ctx, `SELECT s.conversation, c.title, s.start, s.text, bm25(segments_fts)
FROM segments_fts JOIN segments s ON s.id=segments_fts.rowid JOIN conversations c ON c.id=s.conversation
WHERE segments_fts MATCH ? AND s.person=? AND s.hidden=0 AND c.ignored=0 ORDER BY bm25(segments_fts) LIMIT ?`, q, person, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Conversation, &h.Title, &h.Start, &h.Text, &h.Score); err != nil {
			return nil, err
		}
		h.Score = -h.Score
		out = append(out, h)
	}
	return out, rows.Err()
}

// ftsQuery keeps only words, so a search can't use FTS syntax.
func ftsQuery(q string) string {
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 127 || r == '\'')
	}) {
		w = strings.Trim(w, "'")
		if len(w) > 1 {
			words = append(words, `"`+w+`"`)
		}
	}
	return strings.Join(words, " OR ")
}

// Vectors lists a person's summarized conversations with embeddings.
func (d *DB) Vectors(ctx context.Context, person int64) ([]Conversation, error) {
	return d.convs(ctx, `WHERE person=? AND vec IS NOT NULL AND ignored=0`, person)
}

// ---- memories, actions, moments ----

type Memory struct {
	ID           int64     `json:"id"`
	Person       int64     `json:"-"`
	Conversation int64     `json:"conversation"`
	Text         string    `json:"text"`
	Created      int64     `json:"created"`
	Vec          []float32 `json:"-"`
}

func (d *DB) AddMemory(ctx context.Context, m Memory) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO memories(person, conversation, text, created, vec) VALUES(?,?,?,?,?)`,
		m.Person, m.Conversation, m.Text, now(), Vec(m.Vec))
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (d *DB) Memories(ctx context.Context, person int64, limit int) ([]Memory, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, person, conversation, text, created, vec FROM memories WHERE person=? ORDER BY id DESC LIMIT ?`, person, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Memory
	for rows.Next() {
		var m Memory
		var v []byte
		if err := rows.Scan(&m.ID, &m.Person, &m.Conversation, &m.Text, &m.Created, &v); err != nil {
			return nil, err
		}
		m.Vec = Unvec(v)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (d *DB) DropMemory(ctx context.Context, id, person int64) error {
	_, err := d.ExecContext(ctx, `DELETE FROM memories WHERE id=? AND person=?`, id, person)
	return err
}

// ClearDerived drops a conversation's old memories and new action items
// before it is summarized again.
func (d *DB) ClearDerived(ctx context.Context, conv int64) {
	d.ExecContext(ctx, `DELETE FROM memories WHERE conversation=?`, conv)
	d.ExecContext(ctx, `DELETE FROM actions WHERE conversation=? AND status='new'`, conv)
	d.ExecContext(ctx, `DELETE FROM events WHERE conversation=? AND status='new'`, conv)
}

type Action struct {
	ID           int64  `json:"id"`
	Person       int64  `json:"-"`
	Conversation int64  `json:"conversation"`
	Text         string `json:"text"`
	Due          string `json:"due,omitempty"`
	Status       string `json:"status"`
	Ref          string `json:"ref,omitempty"`
	Created      int64  `json:"created"`
}

func (d *DB) AddAction(ctx context.Context, a Action) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO actions(person, conversation, text, due, created) VALUES(?,?,?,?,?)`,
		a.Person, a.Conversation, a.Text, a.Due, now())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (d *DB) Actions(ctx context.Context, person int64, status string) ([]Action, error) {
	q, args := `SELECT id, person, conversation, text, due, status, ref, created FROM actions WHERE person=?`, []any{person}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	rows, err := d.QueryContext(ctx, q+` ORDER BY id DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Action
	for rows.Next() {
		var a Action
		if err := rows.Scan(&a.ID, &a.Person, &a.Conversation, &a.Text, &a.Due, &a.Status, &a.Ref, &a.Created); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *DB) Action(ctx context.Context, id, person int64) (Action, error) {
	var a Action
	err := d.QueryRowContext(ctx, `SELECT id, person, conversation, text, due, status, ref, created FROM actions WHERE id=? AND person=?`, id, person).
		Scan(&a.ID, &a.Person, &a.Conversation, &a.Text, &a.Due, &a.Status, &a.Ref, &a.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// SetActionText changes a to-do's words and due (when it was renamed or moved
// where it lives, in ALLGlance).
func (d *DB) SetActionText(ctx context.Context, id, person int64, text, due string) error {
	_, err := d.ExecContext(ctx, `UPDATE actions SET text=?, due=? WHERE id=? AND person=?`, text, due, id, person)
	return err
}

func (d *DB) SetAction(ctx context.Context, id, person int64, status, ref string) error {
	_, err := d.ExecContext(ctx, `UPDATE actions SET status=?, ref=? WHERE id=? AND person=?`, status, ref, id, person)
	return err
}

type Moment struct {
	ID     int64  `json:"id"`
	Person int64  `json:"-"`
	At     int64  `json:"at"`
	Note   string `json:"note,omitempty"`
}

func (d *DB) AddMoment(ctx context.Context, person, at int64, note string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO moments(person, at, note) VALUES(?,?,?)`, person, at, note)
	return err
}

func (d *DB) Moments(ctx context.Context, person, from, to int64) ([]Moment, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, person, at, note FROM moments WHERE person=? AND at>=? AND at<? ORDER BY at`, person, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Moment
	for rows.Next() {
		var m Moment
		if err := rows.Scan(&m.ID, &m.Person, &m.At, &m.Note); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- asks (hold to ask) ----

type Ask struct {
	ID       int64  `json:"id"`
	Person   int64  `json:"-"`
	Device   string `json:"device,omitempty"`
	Start    int64  `json:"start"`
	End      int64  `json:"end"`
	Question string `json:"question"`
	Answer   string `json:"answer"`
	Via      string `json:"via,omitempty"`
	Status   string `json:"status"`
	Created  int64  `json:"created"`
}

func (d *DB) StartAsk(ctx context.Context, person int64, device string, start int64) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO asks(person, device, start, created) VALUES(?,?,?,?)`, person, device, start, now())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// ListeningAsk is the person's open ask on that device, if any.
func (d *DB) ListeningAsk(ctx context.Context, person int64, device string) (Ask, error) {
	return d.ask(ctx, `WHERE person=? AND device=? AND status='listening' ORDER BY id DESC LIMIT 1`, person, device)
}

func (d *DB) GetAsk(ctx context.Context, id, person int64) (Ask, error) {
	return d.ask(ctx, `WHERE id=? AND person=?`, id, person)
}

func (d *DB) ask(ctx context.Context, where string, args ...any) (Ask, error) {
	var a Ask
	err := d.QueryRowContext(ctx, `SELECT id, person, device, start, end, question, answer, via, status, created FROM asks `+where, args...).
		Scan(&a.ID, &a.Person, &a.Device, &a.Start, &a.End, &a.Question, &a.Answer, &a.Via, &a.Status, &a.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (d *DB) UpdateAsk(ctx context.Context, a Ask) error {
	_, err := d.ExecContext(ctx, `UPDATE asks SET end=?, question=?, answer=?, via=?, status=? WHERE id=?`,
		a.End, a.Question, a.Answer, a.Via, a.Status, a.ID)
	return err
}

// Asks lists a person's asks after an id (the phone polls for answers).
func (d *DB) Asks(ctx context.Context, person, after int64) ([]Ask, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, person, device, start, end, question, answer, via, status, created FROM asks WHERE person=? AND id>? ORDER BY id DESC LIMIT 50`, person, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		var a Ask
		if err := rows.Scan(&a.ID, &a.Person, &a.Device, &a.Start, &a.End, &a.Question, &a.Answer, &a.Via, &a.Status, &a.Created); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---- outbox ----

type Out struct {
	ID     int64
	Target string
	Body   string
	Tries  int
}

func (d *DB) Enqueue(ctx context.Context, target, body string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO outbox(target, body, next_at) VALUES(?,?,?)`, target, body, now())
	return err
}

func (d *DB) DueOut(ctx context.Context, limit int) ([]Out, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, target, body, tries FROM outbox WHERE next_at<=? ORDER BY id LIMIT ?`, now(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Out
	for rows.Next() {
		var o Out
		if err := rows.Scan(&o.ID, &o.Target, &o.Body, &o.Tries); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (d *DB) Sent(ctx context.Context, id int64) {
	d.ExecContext(ctx, `DELETE FROM outbox WHERE id=?`, id)
}

// Retry backs off up to an hour; after 48 tries (about two days) it gives up.
func (d *DB) Retry(ctx context.Context, o Out, why string) {
	if o.Tries >= 48 {
		d.Sent(ctx, o.ID)
		return
	}
	wait := int64(30_000) << min(o.Tries, 7)
	if wait > 3_600_000 {
		wait = 3_600_000
	}
	d.ExecContext(ctx, `UPDATE outbox SET tries=tries+1, next_at=?, last_error=? WHERE id=?`, now()+wait, why, o.ID)
}

func (d *DB) OutboxCounts(ctx context.Context) map[string]int {
	out := map[string]int{}
	rows, err := d.QueryContext(ctx, `SELECT target, COUNT(*) FROM outbox GROUP BY target`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		var n int
		rows.Scan(&t, &n)
		kind, _, _ := strings.Cut(t, ":") // allglance:1:7 counts as allglance
		out[kind] += n
	}
	return out
}

// ---- vectors ----

func Vec(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func Unvec(b []byte) []float32 {
	if len(b) < 4 {
		return nil
	}
	v := make([]float32, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

// Cosine is the similarity of two vectors (0 when they don't match in size).
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// LastAsk is the person's newest ask.
func (d *DB) LastAsk(ctx context.Context, person int64) (Ask, error) {
	return d.ask(ctx, `WHERE person=? ORDER BY id DESC LIMIT 1`, person)
}
