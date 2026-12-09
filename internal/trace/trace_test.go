package trace

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResolveAppliesTheContract(t *testing.T) {
	now := time.Date(2026, 12, 5, 15, 8, 26, 0, time.Local)
	var questions Questions
	if id, orphaned := questions.Resolve("kept-id", "", now); id != "kept-id" || orphaned {
		t.Errorf("host trace ID: got %q orphaned=%v", id, orphaned)
	}

	first, orphaned := questions.Resolve("", "Which vehicle?", now)
	if !strings.HasPrefix(first, "20261205-150826-") || orphaned {
		t.Errorf("question: got %q orphaned=%v", first, orphaned)
	}
	if again, _ := questions.Resolve("", " Which vehicle?\n", now); again != first {
		t.Errorf("the same question got trace %q, want %q", again, first)
	}
	if other, _ := questions.Resolve("", "Which driver?", now); other == first {
		t.Error("a different question joined the first question's trace")
	}

	blank, orphaned := questions.Resolve("", "  ", now)
	if !orphaned {
		t.Error("a blank question should start an orphaned trace")
	}
	if another, _ := questions.Resolve("", "", now); another == blank {
		t.Error("two calls without a question shared an orphaned trace")
	}
}

// TestResolveAgreesUnderConcurrency: calls that carry the same question at
// once, as a host asking two databases in parallel does, get one trace ID.
func TestResolveAgreesUnderConcurrency(t *testing.T) {
	var questions Questions
	ids := make([]string, 16)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i], _ = questions.Resolve("", "What does the open maintenance cost?", time.Now())
		}()
	}
	wg.Wait()
	for i, id := range ids {
		if id != ids[0] {
			t.Fatalf("call %d got trace %s, call 0 got %s", i, id, ids[0])
		}
	}
}

func TestFormatTextIsOneReadableLine(t *testing.T) {
	rows, tables := 1, 3
	when := time.Date(2026, 12, 5, 15, 8, 44, 512e6, time.Local)
	tests := []struct {
		event Event
		want  string
	}{
		{
			Event{Time: when, TraceID: "T1", Connection: "fleet", Tool: "introspect", Status: "ok", ElapsedMS: 1840, Tables: &tables, Question: "Which vehicle is in maintenance?"},
			`2026-12-05 15:08:44.512  T1  fleet  introspect  ok  3 tables  1840ms  question="Which vehicle is in maintenance?"`,
		},
		{
			Event{Time: when, TraceID: "T1", Connection: "fleet", Tool: "validate_and_execute", Status: "ok", ElapsedMS: 412, Rows: &rows, Query: "SELECT id\n  FROM vehicles\n WHERE status = 2"},
			`2026-12-05 15:08:44.512  T1  fleet  validate_and_execute  ok  1 row  412ms  SELECT id FROM vehicles WHERE status = 2`,
		},
		{
			Event{Time: when, TraceID: "T2", Orphaned: true, Connection: "fleet", Tool: "validate_and_execute", Status: "query_error", ElapsedMS: 38, Error: "column \"statu\"\ndoes not exist", Query: "SELECT statu FROM vehicles"},
			`2026-12-05 15:08:44.512  T2  fleet  validate_and_execute  query_error  38ms  (no question from the host)  error: column "statu" does not exist  SELECT statu FROM vehicles`,
		},
	}
	for _, tt := range tests {
		if got := FormatText(tt.event); got != tt.want {
			t.Errorf("\n got  %s\n want %s", got, tt.want)
		}
	}
}

// TestConcurrentRecordsStayWholeLines: many goroutines recording at once must
// leave one complete JSON event per line in both files.
func TestConcurrentRecordsStayWholeLines(t *testing.T) {
	dir := t.TempDir()
	rec, err := Open(dir, func(err error) { t.Errorf("record: %v", err) })
	if err != nil {
		t.Fatal(err)
	}
	const writers, each = 20, 50
	long := strings.Repeat("x", 8<<10) // larger than a pipe buffer
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				rec.Record(Event{TraceID: fmt.Sprintf("w%d-%d", w, i), Tool: "validate_and_execute", Status: "ok", Query: long})
			}
		}()
	}
	wg.Wait()

	files, _ := filepath.Glob(filepath.Join(dir, "traces", "*.jsonl"))
	count := 0
	for _, name := range files {
		f, _ := os.Open(name)
		lines := bufio.NewScanner(f)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			var e Event
			if err := json.Unmarshal(lines.Bytes(), &e); err != nil || e.Query != long {
				t.Fatalf("broken line (%v): %.80q", err, lines.Text())
			}
			count++
		}
		f.Close()
	}
	if count != writers*each {
		t.Fatalf("got %d events, want %d", count, writers*each)
	}
	readable, _ := os.ReadFile(rec.TextLogPath())
	if n := strings.Count(string(readable), "\n"); n != writers*each {
		t.Fatalf("readable log has %d lines, want %d", n, writers*each)
	}
}

func TestOpenPrunesOldTraceFiles(t *testing.T) {
	dir := t.TempDir()
	traces := filepath.Join(dir, "traces")
	if err := os.MkdirAll(traces, 0o700); err != nil {
		t.Fatal(err)
	}
	today := time.Now()
	files := map[string]bool{ // name -> kept
		today.Format(dayLayout) + ".jsonl":                    true,
		today.AddDate(0, 0, -29).Format(dayLayout) + ".jsonl": true,
		today.AddDate(0, 0, -45).Format(dayLayout) + ".jsonl": false,
		"notes.txt": true,
	}
	for name := range files {
		if err := os.WriteFile(filepath.Join(traces, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(dir, nil); err != nil {
		t.Fatal(err)
	}
	for name, kept := range files {
		_, err := os.Stat(filepath.Join(traces, name))
		if exists := err == nil; exists != kept {
			t.Errorf("%s: exists=%v, want %v", name, exists, kept)
		}
	}
}

func TestNilRecorderRecordsNothing(t *testing.T) {
	var rec *Recorder
	rec.Record(Event{TraceID: "x"}) // must not panic
}
