package store

import (
	"context"
	"path/filepath"
	"testing"
)

func open(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "omi.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestStore_PendantStaysWithItsPerson(t *testing.T) {
	db, ctx := open(t), context.Background()
	a, _ := db.AddPerson(ctx, "Wizard", "admin")
	b, _ := db.AddPerson(ctx, "Kid", "member")
	if err := db.SeeDevice(ctx, Device{ID: "omi-AA", Person: a.ID, Battery: -1}); err != nil {
		t.Fatal(err)
	}
	if err := db.SeeDevice(ctx, Device{ID: "omi-AA", Person: b.ID, Battery: -1}); err == nil {
		t.Fatal("a pendant must not move to another person by itself")
	}
}

func TestStore_PiecesGroupByTimeAndSearchIsPerPerson(t *testing.T) {
	db, ctx := open(t), context.Background()
	a, _ := db.AddPerson(ctx, "Wizard", "admin")
	b, _ := db.AddPerson(ctx, "Kid", "member")
	quiet := int64(120_000)
	c1, _ := db.PlaceSegment(ctx, a.ID, "d", 0, 5_000, "the blue truck needs oil", "", false, quiet)
	c2, _ := db.PlaceSegment(ctx, a.ID, "d", 60_000, 65_000, "and new wipers", "", false, quiet)
	c3, _ := db.PlaceSegment(ctx, a.ID, "d", 900_000, 905_000, "dinner at six", "", false, quiet)
	if c1 != c2 || c1 == c3 {
		t.Fatalf("grouping: %d %d %d", c1, c2, c3)
	}
	// a late upload lands in the conversation at its own time
	if late, _ := db.PlaceSegment(ctx, a.ID, "d", 30_000, 32_000, "late words", "", false, quiet); late != c1 {
		t.Fatalf("late piece went to %d, want %d", late, c1)
	}
	db.PlaceSegment(ctx, b.ID, "e", 0, 5_000, "my truck is red", "", false, quiet)
	hits, err := db.SearchWords(ctx, a.ID, `truck" OR *`, 10)
	if err != nil {
		t.Fatalf("odd search words must not break FTS: %v", err)
	}
	if len(hits) != 1 || hits[0].Text != "the blue truck needs oil" {
		t.Fatalf("hits %+v", hits)
	}
}

func TestStore_OutboxBacksOffAndGivesUp(t *testing.T) {
	db, ctx := open(t), context.Background()
	db.Enqueue(ctx, "overseer", "{}")
	due, _ := db.DueOut(ctx, 10)
	if len(due) != 1 {
		t.Fatalf("due %d", len(due))
	}
	db.Retry(ctx, due[0], "down")
	if due, _ := db.DueOut(ctx, 10); len(due) != 0 {
		t.Fatal("a retried item waits before going again")
	}
	if db.OutboxCounts(ctx)["overseer"] != 1 {
		t.Fatal("count")
	}
	o := due[0]
	o.Tries = 48
	db.Retry(ctx, o, "still down")
	if len(db.OutboxCounts(ctx)) != 0 {
		t.Fatal("after 48 tries the item is dropped")
	}
}

func TestStore_PeopleFromConfigLinkAuthentik(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	did, err := d.EnsurePeople(ctx, "Wizard:admin:wizard815, Kid::kiddo ,Guest")
	if err != nil || len(did) != 5 {
		t.Fatalf("%v %v", did, err)
	}
	p, err := d.PersonByAuthentik(ctx, "WIZARD815")
	if err != nil || p.Name != "Wizard" || p.Role != "admin" {
		t.Fatalf("%+v %v", p, err)
	}
	if did, _ := d.EnsurePeople(ctx, "Wizard:admin:wizard815"); len(did) != 0 {
		t.Fatalf("second start changed things: %v", did)
	}
	if _, err := d.EnsurePeople(ctx, "Guest::kiddo"); err == nil {
		t.Fatal("one Authentik user can't be two people")
	}
}
