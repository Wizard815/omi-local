package house

import (
	"encoding/json"
	"testing"
)

func TestHouse_AGBlockReadsEitherLength(t *testing.T) {
	var blocks []AGBlock
	in := `[{"id":"recurring-s1-2026-12-31","title":"Family dinner","date":"2026-12-31","start_time":"18:00","duration_minutes":120,"type":"recurring_task"},
	        {"id":"a","title":"Old shape","start_time":"09:00","duration":45},
	        {"id":"b","title":"Both","duration":20,"duration_minutes":99}]`
	if err := json.Unmarshal([]byte(in), &blocks); err != nil {
		t.Fatal(err)
	}
	if blocks[0].Duration != 120 || blocks[0].StartTime != "18:00" || blocks[0].Title != "Family dinner" || blocks[0].Type != "recurring_task" {
		t.Fatalf("repeating block: %+v", blocks[0])
	}
	if blocks[1].Duration != 45 || blocks[2].Duration != 20 {
		t.Fatalf("durations: %d %d", blocks[1].Duration, blocks[2].Duration)
	}
}
