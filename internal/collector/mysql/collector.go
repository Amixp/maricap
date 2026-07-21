package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/amixp/maricap/internal/mariadb"
	"github.com/amixp/maricap/internal/topology"
)

type DB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Collector struct {
	db     DB
	nodeID string
	now    func() time.Time
}

func New(db DB, nodeID string, now func() time.Time) *Collector {
	return &Collector{db: db, nodeID: nodeID, now: now}
}

type Snapshot struct {
	CapturedAt        time.Time            `json:"captured_at"`
	NodeID            string               `json:"node_id"`
	Version           string               `json:"version"`
	Variables         map[string]string    `json:"variables"`
	NumericStatus     map[string]float64   `json:"numeric_status"`
	TextStatus        map[string]string    `json:"text_status"`
	Capabilities      mariadb.Capabilities `json:"capabilities"`
	Topology          topology.NodeView    `json:"topology"`
	IncomingAddresses []string             `json:"incoming_addresses"`
}

func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	var version string
	if err := c.db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return Snapshot{}, fmt.Errorf("query version: %w", err)
	}
	variables, _, err := readPairs(ctx, c.db, "SHOW GLOBAL VARIABLES")
	if err != nil {
		return Snapshot{}, fmt.Errorf("query global variables: %w", err)
	}
	textStatus, numericStatus, err := readPairs(ctx, c.db, "SHOW GLOBAL STATUS")
	if err != nil {
		return Snapshot{}, fmt.Errorf("query global status: %w", err)
	}
	capabilities, err := mariadb.DetectCapabilities(version, variables)
	if err != nil {
		return Snapshot{}, err
	}
	incoming, err := topology.ParseIncomingAddresses(textStatus["wsrep_incoming_addresses"])
	if err != nil {
		return Snapshot{}, err
	}
	clusterSize := int(numericStatus["wsrep_cluster_size"])
	return Snapshot{
		CapturedAt:        c.now().UTC(),
		NodeID:            c.nodeID,
		Version:           version,
		Variables:         variables,
		NumericStatus:     numericStatus,
		TextStatus:        textStatus,
		Capabilities:      capabilities,
		IncomingAddresses: incoming,
		Topology: topology.NodeView{
			ID:            c.nodeID,
			ClusterUUID:   textStatus["wsrep_cluster_state_uuid"],
			ClusterSize:   clusterSize,
			ClusterStatus: textStatus["wsrep_cluster_status"],
			LocalState:    textStatus["wsrep_local_state_comment"],
		},
	}, nil
}

func readPairs(ctx context.Context, db DB, query string) (map[string]string, map[string]float64, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	text := make(map[string]string)
	numeric := make(map[string]float64)
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, nil, err
		}
		text[name] = value
		if parsed, err := strconv.ParseFloat(value, 64); err == nil {
			numeric[name] = parsed
		}
	}
	return text, numeric, rows.Err()
}

type Digest struct {
	Digest         string `json:"digest"`
	DigestText     string `json:"digest_text"`
	Count          uint64 `json:"count"`
	TimerWait      uint64 `json:"timer_wait"`
	LockTime       uint64 `json:"lock_time"`
	RowsExamined   uint64 `json:"rows_examined"`
	DiskTempTables uint64 `json:"disk_temp_tables"`
	NoIndexUsed    uint64 `json:"no_index_used"`
}

const digestQuery = `SELECT DIGEST, COALESCE(DIGEST_TEXT, ''), COUNT_STAR, SUM_TIMER_WAIT, SUM_LOCK_TIME,
       SUM_ROWS_EXAMINED, SUM_CREATED_TMP_DISK_TABLES, SUM_NO_INDEX_USED
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST IS NOT NULL
ORDER BY SUM_TIMER_WAIT DESC
LIMIT ?`

func (c *Collector) CollectDigests(ctx context.Context, limit int) ([]Digest, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	rows, err := c.db.QueryContext(ctx, digestQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("query statement digests: %w", err)
	}
	defer rows.Close()
	var result []Digest
	for rows.Next() {
		var digest Digest
		if err := rows.Scan(
			&digest.Digest,
			&digest.DigestText,
			&digest.Count,
			&digest.TimerWait,
			&digest.LockTime,
			&digest.RowsExamined,
			&digest.DiskTempTables,
			&digest.NoIndexUsed,
		); err != nil {
			return nil, err
		}
		result = append(result, digest)
	}
	return result, rows.Err()
}
