package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/amixp/maricap/internal/model"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(path string) (*Store, error) {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create sqlite directory: %w", err)
	}
	if directory == "." || directory == string(filepath.Separator) {
		return nil, fmt.Errorf("storage.sqlite_path must use a dedicated private directory")
	}
	if err := os.Chmod(directory, 0o700); err != nil {
		return nil, fmt.Errorf("secure sqlite directory: %w", err)
	}
	info, err := os.Stat(directory)
	if err != nil {
		return nil, fmt.Errorf("stat sqlite directory: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("sqlite directory %s must have permissions 0700", directory)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	store := &Store{db: db}
	if err := store.initialize(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, file := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(file, 0o600); err != nil && !os.IsNotExist(err) {
			_ = db.Close()
			return nil, fmt.Errorf("secure sqlite file: %w", err)
		}
	}
	return store, nil
}

func (s *Store) initialize(ctx context.Context) error {
	for _, pragma := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA foreign_keys=ON",
		"PRAGMA busy_timeout=5000",
	} {
		if _, err := s.db.ExecContext(ctx, pragma); err != nil {
			return fmt.Errorf("initialize sqlite: %w", err)
		}
	}
	const schema = `
CREATE TABLE IF NOT EXISTS metric_samples (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts_ns INTEGER NOT NULL,
    cluster_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    metric_name TEXT NOT NULL,
    metric_value REAL NOT NULL,
    labels_json TEXT NOT NULL,
    quality_json TEXT NOT NULL,
    delivered INTEGER NOT NULL DEFAULT 0,
    UNIQUE(ts_ns, cluster_id, node_id, metric_name, labels_json)
);
CREATE INDEX IF NOT EXISTS metric_samples_range
    ON metric_samples(cluster_id, metric_name, ts_ns);
CREATE INDEX IF NOT EXISTS metric_samples_pending
    ON metric_samples(delivered, id);
CREATE TABLE IF NOT EXISTS digest_hourly (
    hour_ns INTEGER NOT NULL,
    cluster_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    digest TEXT NOT NULL,
    digest_text TEXT NOT NULL,
    count_star INTEGER NOT NULL,
    timer_wait INTEGER NOT NULL,
    lock_time INTEGER NOT NULL,
    rows_examined INTEGER NOT NULL,
    disk_temp_tables INTEGER NOT NULL,
    no_index_used INTEGER NOT NULL,
    PRIMARY KEY(hour_ns, cluster_id, node_id, digest)
);
CREATE INDEX IF NOT EXISTS digest_hourly_range
    ON digest_hourly(cluster_id, hour_ns, timer_wait DESC);
CREATE TABLE IF NOT EXISTS metadata (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("create sqlite schema: %w", err)
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) AppendSamples(ctx context.Context, samples []model.MetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const query = `INSERT INTO metric_samples
    (ts_ns, cluster_id, node_id, metric_name, metric_value, labels_json, quality_json)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(ts_ns, cluster_id, node_id, metric_name, labels_json)
DO UPDATE SET metric_value=excluded.metric_value, quality_json=excluded.quality_json`
	for _, sample := range samples {
		labels, err := marshalObject(sample.Labels)
		if err != nil {
			return err
		}
		quality, err := json.Marshal(sample.QualityFlags)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, query,
			sample.Timestamp.UTC().Truncate(time.Millisecond).UnixNano(), sample.Cluster, sample.Node, sample.Name,
			sample.Value, labels, string(quality),
		); err != nil {
			return fmt.Errorf("append metric sample: %w", err)
		}
	}
	return tx.Commit()
}

func marshalObject(value map[string]string) (string, error) {
	if value == nil {
		value = map[string]string{}
	}
	body, err := json.Marshal(value)
	return string(body), err
}

func (s *Store) PendingSamples(ctx context.Context, limit int) ([]model.MetricSample, error) {
	if limit <= 0 {
		limit = 1000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts_ns, cluster_id, node_id, metric_name,
metric_value, labels_json, quality_json FROM metric_samples
WHERE delivered=0 ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSamples(rows)
}

func (s *Store) AckSamples(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := s.db.ExecContext(ctx, "UPDATE metric_samples SET delivered=1 WHERE id IN ("+placeholders+")", args...)
	return err
}

func (s *Store) QuerySamples(ctx context.Context, cluster, name string, from, to time.Time) ([]model.MetricSample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts_ns, cluster_id, node_id, metric_name,
metric_value, labels_json, quality_json FROM metric_samples
WHERE cluster_id=? AND metric_name=? AND ts_ns>=? AND ts_ns<=? ORDER BY ts_ns, node_id`,
		cluster, name, from.UTC().UnixNano(), to.UTC().UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSamples(rows)
}

type rowScanner interface {
	Next() bool
	Scan(...any) error
	Err() error
}

func scanSamples(rows rowScanner) ([]model.MetricSample, error) {
	var samples []model.MetricSample
	for rows.Next() {
		var sample model.MetricSample
		var timestamp int64
		var labels, quality string
		if err := rows.Scan(&sample.ID, &timestamp, &sample.Cluster, &sample.Node, &sample.Name,
			&sample.Value, &labels, &quality); err != nil {
			return nil, err
		}
		sample.Timestamp = time.Unix(0, timestamp).UTC()
		if err := json.Unmarshal([]byte(labels), &sample.Labels); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(quality), &sample.QualityFlags); err != nil {
			return nil, err
		}
		samples = append(samples, sample)
	}
	return samples, rows.Err()
}

func (s *Store) PruneSamples(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, "DELETE FROM metric_samples WHERE ts_ns < ?", before.UTC().UnixNano())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) UpsertDigest(ctx context.Context, item model.DigestAggregate) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO digest_hourly
(hour_ns, cluster_id, node_id, digest, digest_text, count_star, timer_wait, lock_time,
 rows_examined, disk_temp_tables, no_index_used)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(hour_ns, cluster_id, node_id, digest) DO UPDATE SET
 digest_text=excluded.digest_text, count_star=excluded.count_star,
 timer_wait=excluded.timer_wait, lock_time=excluded.lock_time,
 rows_examined=excluded.rows_examined, disk_temp_tables=excluded.disk_temp_tables,
 no_index_used=excluded.no_index_used`,
		item.Hour.UTC().Truncate(time.Hour).UnixNano(), item.Cluster, item.Node, item.Digest,
		item.DigestText, item.Count, item.TimerWait, item.LockTime, item.RowsExamined,
		item.DiskTempTables, item.NoIndexUsed,
	)
	return err
}

func (s *Store) QueryDigests(ctx context.Context, cluster string, from, to time.Time, limit int) ([]model.DigestAggregate, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `WITH ordered AS (
 SELECT hour_ns, cluster_id, node_id, digest, digest_text,
        count_star, timer_wait, lock_time, rows_examined, disk_temp_tables, no_index_used,
        LAG(count_star) OVER w AS prev_count,
        LAG(timer_wait) OVER w AS prev_timer,
        LAG(lock_time) OVER w AS prev_lock,
        LAG(rows_examined) OVER w AS prev_rows,
        LAG(disk_temp_tables) OVER w AS prev_disk_tmp,
        LAG(no_index_used) OVER w AS prev_no_index
 FROM digest_hourly
 WHERE cluster_id=? AND hour_ns>=? AND hour_ns<=?
 WINDOW w AS (PARTITION BY cluster_id, node_id, digest ORDER BY hour_ns)
), period AS (
 SELECT *,
   CASE WHEN prev_count IS NULL THEN 0 WHEN count_star>=prev_count THEN count_star-prev_count ELSE count_star END AS d_count,
   CASE WHEN prev_timer IS NULL THEN 0 WHEN timer_wait>=prev_timer THEN timer_wait-prev_timer ELSE timer_wait END AS d_timer,
   CASE WHEN prev_lock IS NULL THEN 0 WHEN lock_time>=prev_lock THEN lock_time-prev_lock ELSE lock_time END AS d_lock,
   CASE WHEN prev_rows IS NULL THEN 0 WHEN rows_examined>=prev_rows THEN rows_examined-prev_rows ELSE rows_examined END AS d_rows,
   CASE WHEN prev_disk_tmp IS NULL THEN 0 WHEN disk_temp_tables>=prev_disk_tmp THEN disk_temp_tables-prev_disk_tmp ELSE disk_temp_tables END AS d_disk_tmp,
   CASE WHEN prev_no_index IS NULL THEN 0 WHEN no_index_used>=prev_no_index THEN no_index_used-prev_no_index ELSE no_index_used END AS d_no_index
 FROM ordered
)
SELECT MAX(hour_ns), cluster_id, node_id, digest, MAX(digest_text),
 CASE WHEN COUNT(*)=1 THEN MAX(count_star) ELSE SUM(d_count) END AS period_count,
 CASE WHEN COUNT(*)=1 THEN MAX(timer_wait) ELSE SUM(d_timer) END AS period_timer,
 CASE WHEN COUNT(*)=1 THEN MAX(lock_time) ELSE SUM(d_lock) END AS period_lock,
 CASE WHEN COUNT(*)=1 THEN MAX(rows_examined) ELSE SUM(d_rows) END AS period_rows,
 CASE WHEN COUNT(*)=1 THEN MAX(disk_temp_tables) ELSE SUM(d_disk_tmp) END AS period_disk_tmp,
 CASE WHEN COUNT(*)=1 THEN MAX(no_index_used) ELSE SUM(d_no_index) END AS period_no_index
FROM period
GROUP BY cluster_id, node_id, digest
ORDER BY period_timer DESC LIMIT ?`, cluster, from.UTC().UnixNano(), to.UTC().UnixNano(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []model.DigestAggregate
	for rows.Next() {
		var item model.DigestAggregate
		var hour int64
		if err := rows.Scan(&hour, &item.Cluster, &item.Node, &item.Digest, &item.DigestText,
			&item.Count, &item.TimerWait, &item.LockTime, &item.RowsExamined,
			&item.DiskTempTables, &item.NoIndexUsed); err != nil {
			return nil, err
		}
		item.Hour = time.Unix(0, hour).UTC()
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Store) PruneDigests(ctx context.Context, before time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, "DELETE FROM digest_hourly WHERE hour_ns < ?", before.UTC().UnixNano())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
