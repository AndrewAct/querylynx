// Package trace records what QueryLynx executed, one event per tool call, on the
// user's machine. Each event is written twice: as a JSON line in a daily file
// under traces/ (for programs, kept 30 days) and as a readable line in
// querylynx.log (for people: `tail -f` it while an agent works).
//
// Trace IDs group the calls that answer one question. The server mints an ID on
// the first call that carries the user's question; the host passes it back on
// later calls. Within one host session, a call that repeats a question without
// a trace ID joins that question's trace, so a host that asks two databases at
// once still produces one trace. A call with neither starts an orphaned trace,
// so it is still recorded rather than dropped.
package trace

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// EnvDir overrides the log directory.
const EnvDir = "QUERYLYNX_LOG_DIR"

const (
	// Retention is how long daily trace files are kept.
	Retention = 30 * 24 * time.Hour
	// PreviewRows is how many result rows an event keeps; the full result is not logged.
	PreviewRows = 5
	// maxTextLog is the size at which querylynx.log moves to querylynx.log.1.
	maxTextLog = 10 << 20
	// maxTextQuery bounds the SQL shown on one readable line; JSONL keeps it whole.
	maxTextQuery = 1000

	dayLayout   = "2006-01-02"
	tracesDir   = "traces"
	textLogName = "querylynx.log"
)

// Event is one tool call.
type Event struct {
	Time    time.Time `json:"time"`
	TraceID string    `json:"trace_id"`
	// Orphaned: the host sent neither a question nor a trace ID.
	Orphaned bool `json:"orphaned,omitempty"`
	// Session identifies one querylynx process, i.e. one host session.
	Session    string `json:"session"`
	Tool       string `json:"tool"`
	Connection string `json:"connection"`
	Question   string `json:"question,omitempty"`
	Query      string `json:"query,omitempty"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	// Status is "ok" or the error code (timeout, query_error, ...).
	Status    string   `json:"status"`
	Error     string   `json:"error,omitempty"`
	Rows      *int     `json:"rows,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Columns   []string `json:"columns,omitempty"`
	Preview   [][]any  `json:"preview,omitempty"`
	Tables    *int     `json:"tables,omitempty"`
}

// NewID returns a trace ID that sorts by time and reads at a glance,
// e.g. 20261205-150826-3f9a1c.
func NewID(now time.Time) string {
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	return now.Format("20060102-150405") + "-" + hex.EncodeToString(suffix)
}

// Questions remembers the trace ID minted for each question in one host
// session. Hosts often send the question, without a trace ID, on several calls
// at once (one per database); without this memory each call would start its own
// trace. The zero value is ready to use and safe for concurrent calls.
//
// A question asked again later in the same session joins its earlier trace:
// the second asking is recorded as a retry, which is what it usually is.
type Questions struct {
	mu  sync.Mutex
	ids map[string]string
}

// Resolve applies the trace ID contract to one call: a trace ID from the host
// is kept; a question already seen in this session gets its trace ID; a new
// question gets a new ID. A call with neither is orphaned and shares nothing.
func (q *Questions) Resolve(traceID, question string, now time.Time) (id string, orphaned bool) {
	if traceID != "" {
		return traceID, false
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return NewID(now), true
	}

	// Look up and mint under one lock, so concurrent calls agree on the ID.
	q.mu.Lock()
	defer q.mu.Unlock()
	if id, seen := q.ids[question]; seen {
		return id, false
	}
	if q.ids == nil {
		q.ids = map[string]string{}
	}
	id = NewID(now)
	q.ids[question] = id
	return id, false
}

// DefaultDir returns $QUERYLYNX_LOG_DIR, else ~/Library/Logs/querylynx on macOS,
// else $XDG_STATE_HOME/querylynx, else ~/.local/state/querylynx.
func DefaultDir() (string, error) {
	if dir := os.Getenv(EnvDir); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("trace: locate home directory: %w", err)
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Logs", "querylynx"), nil
	}
	if state := os.Getenv("XDG_STATE_HOME"); state != "" {
		return filepath.Join(state, "querylynx"), nil
	}
	return filepath.Join(home, ".local", "state", "querylynx"), nil
}

// Recorder appends events to the log directory. Several querylynx processes
// (one per host session) may share a directory: each line is one locked append.
// A nil *Recorder records nothing.
type Recorder struct {
	dir     string
	session string
	// warn reports the first write failure; recording never fails a tool call.
	warn func(error)

	mu     sync.Mutex
	warned bool
}

// Open prepares dir, removes trace files past Retention, and returns a Recorder
// whose events carry a new session ID. warn receives the first write failure.
func Open(dir string, warn func(error)) (*Recorder, error) {
	if err := os.MkdirAll(filepath.Join(dir, tracesDir), 0o700); err != nil {
		return nil, fmt.Errorf("trace: %w", err)
	}
	now := time.Now()
	if err := prune(filepath.Join(dir, tracesDir), now); err != nil {
		return nil, err
	}
	rotateTextLog(filepath.Join(dir, textLogName))
	return &Recorder{dir: dir, session: NewID(now), warn: warn}, nil
}

// TextLogPath is the readable log to `tail -f`.
func (r *Recorder) TextLogPath() string { return filepath.Join(r.dir, textLogName) }

// Record writes e to today's trace file and the readable log.
func (r *Recorder) Record(e Event) {
	if r == nil {
		return
	}
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	e.Session = r.session
	line, err := json.Marshal(e)
	if err == nil {
		err = errors.Join(
			appendLine(filepath.Join(r.dir, tracesDir, e.Time.Format(dayLayout)+".jsonl"), line),
			appendLine(r.TextLogPath(), []byte(FormatText(e))),
		)
	}
	if err != nil {
		r.warnOnce(err)
	}
}

func (r *Recorder) warnOnce(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.warned || r.warn == nil {
		return
	}
	r.warned = true
	r.warn(fmt.Errorf("trace: %w (further trace errors are not reported)", err))
}

// FormatText renders e as one readable log line, without a trailing newline:
//
//	2026-12-05 15:08:44.512  20261205-150826-3f9a1c  fleet  validate_and_execute  ok  1 row  412ms  SELECT ...
func FormatText(e Event) string {
	fields := []string{
		e.Time.Format("2006-01-02 15:04:05.000"),
		e.TraceID,
		e.Connection,
		e.Tool,
		e.Status,
	}
	if e.Tables != nil {
		fields = append(fields, plural(*e.Tables, "table"))
	}
	if e.Rows != nil {
		rows := plural(*e.Rows, "row")
		if e.Truncated {
			rows += " (truncated)"
		}
		fields = append(fields, rows)
	}
	fields = append(fields, fmt.Sprintf("%dms", e.ElapsedMS))
	if e.Orphaned {
		fields = append(fields, "(no question from the host)")
	}
	if e.Question != "" {
		fields = append(fields, fmt.Sprintf("question=%q", e.Question))
	}
	if e.Error != "" {
		fields = append(fields, "error: "+oneLine(e.Error, maxTextQuery))
	}
	if e.Query != "" {
		fields = append(fields, oneLine(e.Query, maxTextQuery))
	}
	return strings.Join(fields, "  ")
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// oneLine collapses whitespace so a multi-line query stays on one log line.
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > limit {
		return s[:limit] + " …"
	}
	return s
}

// appendLine writes line plus a newline as one locked append.
func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lock(f); err != nil {
		return err
	}
	defer unlock(f)
	_, err = f.Write(append(line, '\n'))
	return err
}

// prune removes daily trace files older than Retention, judged by the date in
// their names. Other files are left alone.
func prune(dir string, now time.Time) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("trace: %w", err)
	}
	cutoff := now.Add(-Retention)
	for _, entry := range entries {
		day, err := time.ParseInLocation(dayLayout, strings.TrimSuffix(entry.Name(), ".jsonl"), now.Location())
		if err != nil || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		if day.AddDate(0, 0, 1).Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
	return nil
}

// rotateTextLog moves an oversized readable log aside, keeping one old copy.
func rotateTextLog(path string) {
	if info, err := os.Stat(path); err == nil && info.Size() > maxTextLog {
		_ = os.Rename(path, path+".1")
	}
}
