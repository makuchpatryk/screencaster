// Package sqlite is the job store of the MCP server: the jobs table, its
// stored JSON and the startup clean-up (FR-014, FR-015, ARCHITECTURE §10). It
// implements jobs.Store and knows nothing about MCP.
package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // database/sql driver "sqlite"

	"screencaster/internal/adapters/lock"
	"screencaster/internal/app/jobs"
	"screencaster/internal/app/renderer"
	"screencaster/internal/domain/failure"
)

var _ jobs.Store = (*Store)(nil)

// ErrNotFound means no job has the requested ID. It is the use case's error, so
// the worker and the MCP handlers test for one value.
var ErrNotFound = jobs.ErrNotFound

// timeLayout is RFC 3339 in UTC, fixed-width to the nanosecond. RFC3339Nano
// drops trailing zeros, which would break the lexical ordering that FIFO
// relies on.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

const schemaTable = `
CREATE TABLE IF NOT EXISTS jobs (
  id           TEXT PRIMARY KEY,
  script_path  TEXT NOT NULL,
  demo_name    TEXT NOT NULL,
  languages    TEXT NOT NULL,
  subtitles    INTEGER NOT NULL DEFAULT 0,
  audio        INTEGER NOT NULL DEFAULT 1,
  status       TEXT NOT NULL CHECK (status IN ('queued','running','cancelled','succeeded','failed')),
  created_at   TEXT NOT NULL,
  started_at   TEXT,
  finished_at  TEXT,
  outputs_json TEXT,
  error_json   TEXT,
  script       TEXT
);`

const schemaIndex = `CREATE INDEX IF NOT EXISTS jobs_status_created ON jobs(status, created_at);`

const schema = schemaTable + "\n" + schemaIndex

const columns = `id, script_path, demo_name, languages, subtitles, audio, status, created_at, started_at, finished_at, outputs_json, error_json, script`

// Store is the job table. now is injected so tests control the timestamps.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (and creates) the database at path with WAL and a 5 s busy
// timeout. One connection serves all callers: the load is a few queries a
// minute, and it keeps the per-connection pragmas trivially right. The state
// dir is secured 0700 and the db file (and its -wal/-shm, once they exist)
// 0600, so jobs' clear-text cookies (the script snapshot) are not
// world-readable (M4); any of those chmods failing refuses to open rather
// than run with a wider mode than intended (fail closed).
func Open(path string, now func() time.Time) (*Store, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	if err := secure(dir, 0o700); err != nil {
		return nil, err
	}
	// Pre-created here, 0600, so the driver below never creates it with the
	// process umask first.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	if err := secure(path, 0o600); err != nil {
		return nil, err
	}

	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	for _, c := range [][2]string{
		{"script", "TEXT"},
		{"subtitles", "INTEGER NOT NULL DEFAULT 0"},
		{"audio", "INTEGER NOT NULL DEFAULT 1"},
	} {
		if err := addColumn(db, c[0], c[1]); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if err := allowCancelledStatus(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	// WAL mode creates -wal and -shm alongside path; secure them too, once
	// Exec above has had the driver create them.
	for _, suffix := range []string{"-wal", "-shm"} {
		p := path + suffix
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("stat %s: %w", p, err)
		}
		if err := secure(p, 0o600); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return &Store{db: db, now: now}, nil
}

// secure chmods path to mode. The hint names the fix for a leftover from a
// root-owned container run, the common way this fails (M4).
func secure(path string, mode os.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("secure %s: %w (fix: chown -R $(id -u):$(id -g) .screencaster)", path, err)
	}
	return nil
}

// addColumn brings a jobs.db from before a column up to date: it adds the
// column when the table lacks it, with ddl as its definition. Old rows get the
// column's own default or NULL, so each caller picks the one that is true for a
// row written before the feature (script: NULL, a snapshot none was taken of;
// subtitles: 0, the feature did not exist; audio: 1, narration always was).
func addColumn(db *sql.DB, name, ddl string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('jobs')`)
	if err != nil {
		return fmt.Errorf("read jobs columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var have string
		if err := rows.Scan(&have); err != nil {
			return fmt.Errorf("read jobs columns: %w", err)
		}
		if have == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read jobs columns: %w", err)
	}
	if _, err := db.Exec(`ALTER TABLE jobs ADD COLUMN ` + name + ` ` + ddl); err != nil {
		return fmt.Errorf("add %s column: %w", name, err)
	}
	return nil
}

// allowCancelledStatus brings a jobs.db from before cancel_render up to date.
// SQLite cannot change a CHECK constraint, so a table whose status check does
// not name 'cancelled' is rebuilt in one transaction: same rows, same rowid
// order (the FIFO tie-break), same index. A fresh or already migrated table is
// left alone (decision D3). The columns script and subtitles exist by now.
func allowCancelledStatus(db *sql.DB) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'jobs'`).Scan(&ddl); err != nil {
		return fmt.Errorf("read jobs schema: %w", err)
	}
	if strings.Contains(ddl, "'cancelled'") {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("migrate jobs: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		strings.Replace(schemaTable, "jobs (", "jobs_new (", 1),
		`INSERT INTO jobs_new (` + columns + `) SELECT ` + columns + ` FROM jobs ORDER BY rowid`,
		`DROP TABLE jobs`,
		`ALTER TABLE jobs_new RENAME TO jobs`,
		schemaIndex,
	} {
		if _, err := tx.Exec(q); err != nil {
			return fmt.Errorf("migrate jobs to allow cancelled: %w", err)
		}
	}
	return tx.Commit()
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) stamp() string { return s.now().UTC().Format(timeLayout) }

// Recover implements BR-009: every queued or running job becomes failed with
// the message "interrupted". It runs before the server accepts calls. The
// script snapshot is cleared too (M4): a terminal job never needs it again.
func (s *Store) Recover(ctx context.Context) error {
	errJSON, err := json.Marshal(toFailureRecord(failure.Interrupted()))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, error_json = ?, finished_at = ?, script = NULL WHERE status IN (?, ?)`,
		jobs.Failed, string(errJSON), s.stamp(), jobs.Queued, jobs.Running)
	if err != nil {
		return fmt.Errorf("mark interrupted jobs: %w", err)
	}
	return nil
}

// RemoveStaleTemp empties tmpDir of what interrupted renders left, but only
// while it holds the render lock at lockPath: a CLI render running right now
// owns its temp dir there too (ARCHITECTURE §6.3, §11). When the lock is held
// nothing is removed; the next start cleans up.
func RemoveStaleTemp(lockPath, tmpDir string) error {
	l, err := lock.TryAcquire(lockPath)
	if errors.Is(err, lock.ErrHeld) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()

	entries, err := os.ReadDir(tmpDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list %s: %w", tmpDir, err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(tmpDir, e.Name())); err != nil {
			return fmt.Errorf("remove stale temp dir: %w", err)
		}
	}
	return nil
}

// Insert stores a queued job and returns its position in the queue.
func (s *Store) Insert(ctx context.Context, j jobs.NewJob) (int, error) {
	langs, err := json.Marshal(j.Languages)
	if err != nil {
		return 0, err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO jobs (id, script_path, demo_name, languages, subtitles, audio, status, created_at, script) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.ScriptPath, j.DemoName, string(langs), j.Subtitles, j.Audio, jobs.Queued, s.stamp(), string(j.Script))
	if err != nil {
		return 0, fmt.Errorf("insert job: %w", err)
	}
	return s.Position(ctx, j.ID)
}

// Position is 1 plus the queued jobs submitted before id; rowid breaks ties
// between jobs stamped with the same instant. It is 0 for a job that is not
// queued and ErrNotFound for an unknown one.
func (s *Store) Position(ctx context.Context, id string) (int, error) {
	var pos sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
SELECT CASE WHEN me.status = ? THEN
  (SELECT COUNT(*) + 1 FROM jobs j
   WHERE j.status = ? AND (j.created_at, j.rowid) < (me.created_at, me.rowid))
END
FROM jobs me WHERE me.id = ?`, jobs.Queued, jobs.Queued, id).Scan(&pos)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("position of %s: %w", id, err)
	}
	return int(pos.Int64), nil
}

// Get returns the job with id, or ErrNotFound. A queued job carries its
// position.
func (s *Store) Get(ctx context.Context, id string) (jobs.Job, error) {
	j, err := scan(s.db.QueryRowContext(ctx, `SELECT `+columns+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Job{}, ErrNotFound
	}
	if err != nil {
		return jobs.Job{}, fmt.Errorf("get job %s: %w", id, err)
	}
	if j.Position, err = s.Position(ctx, id); err != nil {
		return jobs.Job{}, err
	}
	return j, nil
}

// Next returns the oldest queued job, or jobs.ErrEmpty.
func (s *Store) Next(ctx context.Context) (jobs.Job, error) {
	j, err := scan(s.db.QueryRowContext(ctx,
		`SELECT `+columns+` FROM jobs WHERE status = ? ORDER BY created_at, rowid LIMIT 1`, jobs.Queued))
	if errors.Is(err, sql.ErrNoRows) {
		return jobs.Job{}, jobs.ErrEmpty
	}
	if err != nil {
		return jobs.Job{}, fmt.Errorf("next job: %w", err)
	}
	return j, nil
}

// Start marks the job running. It is conditional on the job still being
// queued, so a job cancel_render removed first is jobs.ErrNotQueued, not
// resurrected.
func (s *Store) Start(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = ?, started_at = ? WHERE id = ? AND status = ?`,
		jobs.Running, s.stamp(), id, jobs.Queued)
	if err != nil {
		return fmt.Errorf("start job %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return jobs.ErrNotQueued
	}
	return nil
}

// CancelQueued turns a queued job into cancelled: finished now, snapshot
// blanked like any terminal job (M4), no outputs and no error. false when the
// job was not queued.
func (s *Store) CancelQueued(ctx context.Context, id string) (bool, error) {
	return s.cancel(ctx, id, jobs.Queued)
}

// MarkCancelled turns a running job into cancelled, written by the worker once
// the render has stopped. false when the job was not running.
func (s *Store) MarkCancelled(ctx context.Context, id string) (bool, error) {
	return s.cancel(ctx, id, jobs.Running)
}

func (s *Store) cancel(ctx context.Context, id string, from jobs.Status) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, finished_at = ?, outputs_json = NULL, error_json = NULL, script = NULL WHERE id = ? AND status = ?`,
		jobs.Cancelled, s.stamp(), id, from)
	if err != nil {
		return false, fmt.Errorf("cancel job %s: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("cancel job %s: %w", id, err)
	}
	return n > 0, nil
}

// Finish stores the result of a running job: failed when f is not nil, else
// succeeded; a job that is not running (cancelled meanwhile) is left as it is. The
// script snapshot is cleared too (M4): render has already started (BR-007
// keeps the row), and a terminal job never needs it again.
func (s *Store) Finish(ctx context.Context, id string, outs []renderer.Output, f *failure.Failure) error {
	status := jobs.Succeeded
	var outJSON, errJSON any
	if f != nil {
		status = jobs.Failed
		b, err := json.Marshal(toFailureRecord(f))
		if err != nil {
			return err
		}
		errJSON = string(b)
	} else {
		b, err := json.Marshal(toOutputRecords(outs))
		if err != nil {
			return err
		}
		outJSON = string(b)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET status = ?, finished_at = ?, outputs_json = ?, error_json = ?, script = NULL WHERE id = ? AND status = ?`,
		status, s.stamp(), outJSON, errJSON, id, jobs.Running)
	if err != nil {
		return fmt.Errorf("finish job %s: %w", id, err)
	}
	return nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scan(r rowScanner) (jobs.Job, error) {
	var (
		j                           jobs.Job
		langs, created              string
		started, finished, out, err sql.NullString
		script                      sql.NullString
	)
	if e := r.Scan(&j.ID, &j.ScriptPath, &j.DemoName, &langs, &j.Subtitles, &j.Audio, &j.Status, &created, &started, &finished, &out, &err, &script); e != nil {
		return jobs.Job{}, e
	}
	if script.Valid {
		j.Script = []byte(script.String)
	}
	if e := json.Unmarshal([]byte(langs), &j.Languages); e != nil {
		return jobs.Job{}, fmt.Errorf("decode languages: %w", e)
	}
	var e error
	if j.CreatedAt, e = time.Parse(timeLayout, created); e != nil {
		return jobs.Job{}, e
	}
	if j.StartedAt, e = parseTime(started); e != nil {
		return jobs.Job{}, e
	}
	if j.FinishedAt, e = parseTime(finished); e != nil {
		return jobs.Job{}, e
	}
	if out.Valid {
		var recs []outputRecord
		if e := json.Unmarshal([]byte(out.String), &recs); e != nil {
			return jobs.Job{}, fmt.Errorf("decode outputs: %w", e)
		}
		j.Outputs = fromOutputRecords(recs)
	}
	if err.Valid {
		var rec failureRecord
		if e := json.Unmarshal([]byte(err.String), &rec); e != nil {
			return jobs.Job{}, fmt.Errorf("decode error: %w", e)
		}
		j.Error = rec.failure()
	}
	return j, nil
}

func parseTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := time.Parse(timeLayout, s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
