package model

import "time"

type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityCritical Severity = "critical"
)

type Confidence string

const (
	ConfidenceLow    Confidence = "low"
	ConfidenceMedium Confidence = "medium"
	ConfidenceHigh   Confidence = "high"
)

type ChangeClass string

const (
	ChangeNone          ChangeClass = "none"
	ChangeDynamic       ChangeClass = "dynamic"
	ChangeRestartNeeded ChangeClass = "restart_required"
	ChangeManual        ChangeClass = "manual"
)

type Scope struct {
	Cluster string `json:"cluster"`
	Node    string `json:"node,omitempty"`
}

type Value struct {
	Value float64 `json:"value"`
	Unit  string  `json:"unit"`
}

type EvidenceWindow struct {
	From         time.Time `json:"from"`
	To           time.Time `json:"to"`
	Completeness float64   `json:"completeness"`
}

type Finding struct {
	RuleID          string         `json:"rule_id"`
	Severity        Severity       `json:"severity"`
	Confidence      Confidence     `json:"confidence"`
	Scope           Scope          `json:"scope"`
	Observed        Value          `json:"observed"`
	Recommended     Value          `json:"recommended"`
	Formula         string         `json:"formula"`
	Reason          string         `json:"reason"`
	ChangeClass     ChangeClass    `json:"change_class"`
	RequiresRestart bool           `json:"requires_restart"`
	SuppressedBy    []string       `json:"suppressed_by,omitempty"`
	Evidence        EvidenceWindow `json:"evidence"`
}

type Report struct {
	SchemaVersion int               `json:"schema_version"`
	GeneratedAt   time.Time         `json:"generated_at"`
	Cluster       string            `json:"cluster"`
	SourceBackend string            `json:"source_backend"`
	Evidence      EvidenceWindow    `json:"evidence"`
	Findings      []Finding         `json:"findings"`
	QueryDigests  []DigestAggregate `json:"query_digests,omitempty"`
}
