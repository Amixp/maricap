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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create sqlite directory: %w", err)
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
			sample.Timestamp.UTC().UnixNano(), sample.Cluster, sample.Node, sample.Name,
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
	rows, err := s.db.QueryContext(ctx, `SELECT hour_ns, cluster_id, node_id, digest,
digest_text, count_star, timer_wait, lock_time, rows_examined, disk_temp_tables, no_index_used
FROM digest_hourly WHERE cluster_id=? AND hour_ns>=? AND hour_ns<=?
ORDER BY timer_wait DESC LIMIT ?`, cluster, from.UTC().UnixNano(), to.UTC().UnixNano(), limit)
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
