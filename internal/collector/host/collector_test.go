package host_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/collector/host"
)

func TestProcessScopedCommandsCoverMariaDBNamesAndCgroup(t *testing.T) {
	if !strings.Contains(host.CommandMariaRSS, "mariadbd,mysqld") {
		t.Fatalf("RSS command does not cover both MariaDB process names: %s", host.CommandMariaRSS)
	}
	for _, fragment := range []string{"pgrep", "/proc/\"$pid\"/cgroup", "memory.max"} {
		if !strings.Contains(host.CommandCgroup, fragment) {
			t.Fatalf("cgroup command does not contain %q: %s", fragment, host.CommandCgroup)
		}
	}
}

type fakeRunner struct {
	values map[string]string
	errors map[string]error
}

func (f fakeRunner) Run(_ context.Context, command string) ([]byte, error) {
	if err := f.errors[command]; err != nil {
		return nil, err
	}
	return []byte(f.values[command]), nil
}

func TestCollectorReturnsPartialSnapshotWithQualityFlags(t *testing.T) {
	runner := fakeRunner{values: map[string]string{
		host.CommandMeminfo:   "MemTotal: 16384 kB\nMemAvailable: 4096 kB\nSwapTotal: 0 kB\nSwapFree: 0 kB\n",
		host.CommandCPUStat:   "cpu 100 0 50 400 0 0 0 0\n",
		host.CommandCPUPSI:    "some avg10=0.10 avg60=0 avg300=0 total=10\nfull avg10=0 avg60=0 avg300=0 total=0\n",
		host.CommandMemoryPSI: "some avg10=0.20 avg60=0 avg300=0 total=20\nfull avg10=0.01 avg60=0 avg300=0 total=1\n",
		host.CommandDiskPSI:   "some avg10=0.30 avg60=0 avg300=0 total=30\nfull avg10=0.02 avg60=0 avg300=0 total=2\n",
		host.CommandDiskstats: "8 0 sda 1 0 2 3 4 0 5 6 0 7 8\n",
		host.CommandDF:        "Filesystem 1B-blocks Used Available Use% Mounted on\n/dev/sda1 1000 400 600 40% /var/lib/mysql\n",
		host.CommandCgroup:    "8589934592\n",
		host.CommandMariaRSS:  " 1048576\n",
	}, errors: map[string]error{host.CommandNetdev: errors.New("not available")}}
	now := time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC)

	got, err := host.NewCollector(runner, "db1", func() time.Time { return now }).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.NodeID != "db1" || got.CapturedAt != now {
		t.Fatalf("identity = %+v", got)
	}
	if got.CgroupMemoryLimit != 8589934592 || got.MariaDBRSS != 1048576*1024 {
		t.Fatalf("memory limits = %+v", got)
	}
	if len(got.QualityFlags) != 1 || got.QualityFlags[0] != "netdev:not_available" {
		t.Fatalf("quality flags = %v", got.QualityFlags)
	}
}

func TestCollectorFailsWhenEverySourceFails(t *testing.T) {
	errs := make(map[string]error)
	for _, command := range host.Commands() {
		errs[command] = errors.New("offline")
	}
	_, err := host.NewCollector(fakeRunner{errors: errs}, "db1", time.Now).Collect(context.Background())
	if err == nil {
		t.Fatal("Collect() error = nil, want all-sources failure")
	}
}
