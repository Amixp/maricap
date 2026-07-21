package mysql_test

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/amixp/maricap/internal/collector/mysql"
)

func TestCollectBuildsNumericTextAndTopologySnapshot(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT VERSION()")).
		WillReturnRows(sqlmock.NewRows([]string{"VERSION()"}).AddRow("10.11.12-MariaDB"))
	mock.ExpectQuery(regexp.QuoteMeta("SHOW GLOBAL VARIABLES")).
		WillReturnRows(sqlmock.NewRows([]string{"Variable_name", "Value"}).
			AddRow("performance_schema", "ON").
			AddRow("wsrep_on", "ON").
			AddRow("innodb_buffer_pool_size", "1073741824").
			AddRow("innodb_buffer_pool_size_max", "2147483648"))
	mock.ExpectQuery(regexp.QuoteMeta("SHOW GLOBAL STATUS")).
		WillReturnRows(sqlmock.NewRows([]string{"Variable_name", "Value"}).
			AddRow("Threads_connected", "42").
			AddRow("Uptime", "3600").
			AddRow("wsrep_cluster_state_uuid", "cluster-uuid").
			AddRow("wsrep_cluster_size", "3").
			AddRow("wsrep_cluster_status", "Primary").
			AddRow("wsrep_local_state_comment", "Synced").
			AddRow("wsrep_incoming_addresses", "10.0.0.1:3306,10.0.0.2:3306,10.0.0.3:3306"))

	now := time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC)
	collector := mysql.New(db, "db1", func() time.Time { return now })
	got, err := collector.Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.CapturedAt != now || got.NodeID != "db1" {
		t.Fatalf("identity = %+v", got)
	}
	if got.NumericStatus["Threads_connected"] != 42 {
		t.Fatalf("numeric status = %+v", got.NumericStatus)
	}
	if got.TextStatus["wsrep_cluster_status"] != "Primary" {
		t.Fatalf("text status = %+v", got.TextStatus)
	}
	if got.Topology.ClusterUUID != "cluster-uuid" || got.Topology.ClusterSize != 3 || got.Topology.LocalState != "Synced" {
		t.Fatalf("topology = %+v", got.Topology)
	}
	if len(got.IncomingAddresses) != 3 {
		t.Fatalf("incoming addresses = %v", got.IncomingAddresses)
	}
	if !got.Capabilities.PerformanceSchema || !got.Capabilities.WSREP {
		t.Fatalf("capabilities = %+v", got.Capabilities)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectDigestsCapsLimitAtOneHundred(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery("SELECT DIGEST, COALESCE\\(DIGEST_TEXT").WithArgs(100).
		WillReturnRows(sqlmock.NewRows([]string{
			"DIGEST", "DIGEST_TEXT", "COUNT_STAR", "SUM_TIMER_WAIT", "SUM_LOCK_TIME",
			"SUM_ROWS_EXAMINED", "SUM_CREATED_TMP_DISK_TABLES", "SUM_NO_INDEX_USED",
		}).AddRow("abc", "SELECT * FROM t WHERE id = ?", 10, 1_000_000, 100, 20, 2, 1))

	collector := mysql.New(db, "db1", time.Now)
	got, err := collector.CollectDigests(context.Background(), 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Digest != "abc" || got[0].Count != 10 || got[0].DiskTempTables != 2 {
		t.Fatalf("digests = %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
