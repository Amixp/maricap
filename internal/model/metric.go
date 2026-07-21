package model

import "time"

type MetricSample struct {
	ID           int64             `json:"id,omitempty"`
	Timestamp    time.Time         `json:"timestamp"`
	Cluster      string            `json:"cluster"`
	Node         string            `json:"node"`
	Name         string            `json:"name"`
	Value        float64           `json:"value"`
	Labels       map[string]string `json:"labels,omitempty"`
	QualityFlags []string          `json:"quality_flags,omitempty"`
}

type DigestAggregate struct {
	Hour           time.Time `json:"hour"`
	Cluster        string    `json:"cluster"`
	Node           string    `json:"node"`
	Digest         string    `json:"digest"`
	DigestText     string    `json:"digest_text"`
	Count          uint64    `json:"count"`
	TimerWait      uint64    `json:"timer_wait"`
	LockTime       uint64    `json:"lock_time"`
	RowsExamined   uint64    `json:"rows_examined"`
	DiskTempTables uint64    `json:"disk_temp_tables"`
	NoIndexUsed    uint64    `json:"no_index_used"`
}
