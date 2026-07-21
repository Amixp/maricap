package host_test

import (
	"strings"
	"testing"

	"github.com/amixp/maricap/internal/collector/host"
)

func TestParseMeminfoConvertsKiBToBytes(t *testing.T) {
	got, err := host.ParseMeminfo(strings.NewReader("MemTotal:       16384 kB\nMemAvailable:    4096 kB\nSwapTotal:       2048 kB\nSwapFree:        1024 kB\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 16384*1024 || got.Available != 4096*1024 || got.SwapUsed != 1024*1024 {
		t.Fatalf("memory = %+v", got)
	}
}

func TestParseCPUStatSeparatesBusyAndTotalTicks(t *testing.T) {
	got, err := host.ParseCPUStat(strings.NewReader("cpu  100 20 30 400 10 5 6 7 0 0\ncpu0 50 10 15 200 5 2 3 4 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 578 || got.Busy != 168 || got.Cores != 1 {
		t.Fatalf("cpu = %+v, want total=578 busy=168 cores=1", got)
	}
}

func TestParsePressureReadsAvg10AndTotals(t *testing.T) {
	got, err := host.ParsePressure(strings.NewReader("some avg10=0.25 avg60=0.10 avg300=0.05 total=1234\nfull avg10=0.02 avg60=0.01 avg300=0.00 total=12\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.SomeAvg10 != 0.25 || got.FullAvg10 != 0.02 || got.SomeTotal != 1234 {
		t.Fatalf("pressure = %+v", got)
	}
}

func TestParseDiskstatsAndNetdev(t *testing.T) {
	disks, err := host.ParseDiskstats(strings.NewReader("8 0 sda 100 0 200 30 50 0 400 60 1 90 100 0 0 0 0 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if disks["sda"].Reads != 100 || disks["sda"].SectorsWritten != 400 || disks["sda"].IOMillis != 90 {
		t.Fatalf("disks = %+v", disks)
	}
	nets, err := host.ParseNetdev(strings.NewReader("Inter-| Receive | Transmit\n face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n eth0: 1000 10 0 1 0 0 0 0 2000 20 0 2 0 0 0 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if nets["eth0"].ReceiveBytes != 1000 || nets["eth0"].TransmitBytes != 2000 {
		t.Fatalf("nets = %+v", nets)
	}
}

func TestParseDFHandlesMountpointWithSpaces(t *testing.T) {
	input := "Filesystem 1B-blocks Used Available Use% Mounted on\n/dev/sda1 100000 40000 60000 40% /var/lib/mysql\n/dev/sdb1 200000 50000 150000 25% /var/lib/mysql backup\n"
	got, err := host.ParseDF(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Mountpoint != "/var/lib/mysql backup" || got[1].Available != 150000 {
		t.Fatalf("filesystems = %+v", got)
	}
}
