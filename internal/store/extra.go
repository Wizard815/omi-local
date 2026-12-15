package store

import (
	"context"
	"database/sql"
	"errors"
)

// ---- events Omi heard (dates and times said in conversations) ----

type Event struct {
	ID           int64  `json:"id"`
	Person       int64  `json:"-"`
	Conversation int64  `json:"conversation"`
	Title        string `json:"title"`
	Date         string `json:"date"`
	Time         string `json:"time,omitempty"`
	Minutes      int    `json:"minutes,omitempty"`
	Status       string `json:"status"`
	Ref          string `json:"ref,omitempty"`
}

func (d *DB) AddEvent(ctx context.Context, e Event) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO events(person, conversation, title, date, time, minutes, created) VALUES(?,?,?,?,?,?,?)`,
		e.Person, e.Conversation, e.Title, e.Date, e.Time, e.Minutes, now())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

const eventCols = `id, person, conversation, title, date, time, minutes, status, ref`

func scanEvent(sc interface{ Scan(...any) error }) (Event, error) {
	var e Event
	err := sc.Scan(&e.ID, &e.Person, &e.Conversation, &e.Title, &e.Date, &e.Time, &e.Minutes, &e.Status, &e.Ref)
	return e, err
}

// Events lists a person's heard events between two dates (inclusive), not dismissed or cancelled.
func (d *DB) Events(ctx context.Context, person int64, from, to string) ([]Event, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+eventCols+` FROM events WHERE person=? AND date>=? AND date<=? AND status NOT IN ('dismissed','cancelled') ORDER BY date, time`, person, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (d *DB) Event(ctx context.Context, id, person int64) (Event, error) {
	e, err := scanEvent(d.QueryRowContext(ctx, `SELECT `+eventCols+` FROM events WHERE id=? AND person=?`, id, person))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// SetEvent changes an event's fields and status (the person's fixes before adding).
func (d *DB) SetEvent(ctx context.Context, e Event) error {
	_, err := d.ExecContext(ctx, `UPDATE events SET title=?, date=?, time=?, minutes=?, status=?, ref=? WHERE id=? AND person=?`,
		e.Title, e.Date, e.Time, e.Minutes, e.Status, e.Ref, e.ID, e.Person)
	return err
}

// ---- day summaries ----

type DaySummary struct {
	Person  int64  `json:"-"`
	Date    string `json:"date"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Convs   int    `json:"conversations"`
	AsOf    int64  `json:"as_of"`
	Written int64  `json:"written"`
}

func (d *DB) DaySummary(ctx context.Context, person int64, date string) (DaySummary, error) {
	var s DaySummary
	err := d.QueryRowContext(ctx, `SELECT person, date, title, summary, convs, as_of, written FROM days WHERE person=? AND date=?`, person, date).
		Scan(&s.Person, &s.Date, &s.Title, &s.Summary, &s.Convs, &s.AsOf, &s.Written)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

func (d *DB) SaveDay(ctx context.Context, s DaySummary) error {
	_, err := d.ExecContext(ctx, `INSERT INTO days(person, date, title, summary, convs, as_of, written) VALUES(?,?,?,?,?,?,?)
ON CONFLICT(person, date) DO UPDATE SET title=excluded.title, summary=excluded.summary, convs=excluded.convs, as_of=excluded.as_of, written=excluded.written`,
		s.Person, s.Date, s.Title, s.Summary, s.Convs, s.AsOf, now())
	return err
}

// DayChanged is the newest change (ms) to a person's summed-up conversations
// that started in [from, to), and how many there are.
func (d *DB) DayChanged(ctx context.Context, person, from, to int64) (int64, int, error) {
	var newest sql.NullInt64
	var n int
	err := d.QueryRowContext(ctx, `SELECT MAX(touched), COUNT(*) FROM conversations WHERE person=? AND start>=? AND start<? AND status='done' AND mark=0 AND ignored=0`,
		person, from, to).Scan(&newest, &n)
	return newest.Int64, n, err
}

// ---- voices ----

type Voice struct {
	ID     int64     `json:"id"`
	Person int64     `json:"-"`
	Name   string    `json:"name"`
	Me     bool      `json:"me"`
	Vec    []float32 `json:"-"`
	Count  int       `json:"count"`
}

func (d *DB) Voices(ctx context.Context, person int64) ([]Voice, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, person, name, me, vec, count FROM voices WHERE person=? ORDER BY id`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Voice
	for rows.Next() {
		var v Voice
		var b []byte
		if err := rows.Scan(&v.ID, &v.Person, &v.Name, &v.Me, &b, &v.Count); err != nil {
			return nil, err
		}
		v.Vec = Unvec(b)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (d *DB) AddVoice(ctx context.Context, person int64, name string, vec []float32) (int64, error) {
	r, err := d.ExecContext(ctx, `INSERT INTO voices(person, name, vec, created) VALUES(?,?,?,?)`, person, name, Vec(vec), now())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// HeardVoice moves a voice's print toward a new sample (running mean).
func (d *DB) HeardVoice(ctx context.Context, v Voice, vec []float32) error {
	if len(vec) != len(v.Vec) {
		return nil
	}
	n := float32(v.Count)
	mix := make([]float32, len(vec))
	for i := range vec {
		mix[i] = (v.Vec[i]*n + vec[i]) / (n + 1)
	}
	_, err := d.ExecContext(ctx, `UPDATE voices SET vec=?, count=count+1 WHERE id=? AND person=?`, Vec(mix), v.ID, v.Person)
	return err
}

// NameVoice renames a voice; me=true marks it as the wearer (only one is).
func (d *DB) NameVoice(ctx context.Context, id, person int64, name string, me bool) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if me {
		if _, err := tx.ExecContext(ctx, `UPDATE voices SET me=0 WHERE person=?`, person); err != nil {
			return err
		}
	}
	r, err := tx.ExecContext(ctx, `UPDATE voices SET name=?, me=? WHERE id=? AND person=?`, name, me, id, person)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// SetVoiceAt labels the piece a device sent starting at `start`.
func (d *DB) SetVoiceAt(ctx context.Context, person int64, device string, start, voice int64) error {
	_, err := d.ExecContext(ctx, `UPDATE segments SET voice=? WHERE person=? AND device=? AND start=?`, voice, person, device, start)
	return err
}

// ---- queue (House page) ----

type Queue struct {
	Pending  int            `json:"pending_pieces"`
	Open     int            `json:"open_conversations"`
	Waiting  int            `json:"waiting_summary"`
	Failed   int            `json:"failed_summaries"`
	Outbox   map[string]int `json:"outbox"`
	OutError string         `json:"outbox_last_error,omitempty"`
}

func (d *DB) Queue(ctx context.Context) Queue {
	var q Queue
	d.QueryRowContext(ctx, `SELECT COUNT(*) FROM segments WHERE pending=1`).Scan(&q.Pending)
	d.QueryRowContext(ctx, `SELECT
 COALESCE(SUM(status='open'),0), COALESCE(SUM(status='closed'),0), COALESCE(SUM(status='failed'),0) FROM conversations`).Scan(&q.Open, &q.Waiting, &q.Failed)
	q.Outbox = d.OutboxCounts(ctx)
	d.QueryRowContext(ctx, `SELECT last_error FROM outbox WHERE last_error<>'' ORDER BY id DESC LIMIT 1`).Scan(&q.OutError)
	return q
}

// ---- ignoring and editing ----

// SetIgnored marks a conversation "not about me" (1), set aside (2) or not (0).
func (d *DB) SetIgnored(ctx context.Context, id, person int64, v int) error {
	r, err := d.ExecContext(ctx, `UPDATE conversations SET ignored=? WHERE id=? AND person=?`, v, id, person)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// EditSegment changes a piece's text or leaves it out, and sends its
// conversation back to be summed up again. It returns the conversation.
func (d *DB) EditSegment(ctx context.Context, id, person int64, text *string, hidden *bool) (int64, error) {
	var conv int64
	if err := d.QueryRowContext(ctx, `SELECT conversation FROM segments WHERE id=? AND person=?`, id, person).Scan(&conv); err != nil {
		return 0, ErrNotFound
	}
	if text != nil {
		if _, err := d.ExecContext(ctx, `UPDATE segments SET text=? WHERE id=?`, *text, id); err != nil {
			return 0, err
		}
	}
	if hidden != nil {
		if _, err := d.ExecContext(ctx, `UPDATE segments SET hidden=? WHERE id=?`, *hidden, id); err != nil {
			return 0, err
		}
	}
	_, err := d.ExecContext(ctx, `UPDATE conversations SET status='closed', touched=? WHERE id=? AND status IN ('done','failed')`, now(), conv)
	return conv, err
}
