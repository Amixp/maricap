package host

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	CommandMeminfo   = "cat /proc/meminfo"
	CommandCPUStat   = "cat /proc/stat"
	CommandCPUPSI    = "cat /proc/pressure/cpu"
	CommandMemoryPSI = "cat /proc/pressure/memory"
	CommandDiskPSI   = "cat /proc/pressure/io"
	CommandDiskstats = "cat /proc/diskstats"
	CommandNetdev    = "cat /proc/net/dev"
	CommandDF        = "LC_ALL=C df -P -B1"
	CommandCgroup    = "pid=$(pgrep -o -x mariadbd || pgrep -o -x mysqld) && cg=$(awk -F: '$1==\"0\" {print $3; exit} $2 ~ /(^|,)memory(,|$)/ {print $3; exit}' /proc/\"$pid\"/cgroup) && { cat \"/sys/fs/cgroup${cg}/memory.max\" 2>/dev/null || cat \"/sys/fs/cgroup/memory${cg}/memory.limit_in_bytes\"; }"
	CommandMariaRSS  = "ps -C mariadbd,mysqld -o rss="
)

func Commands() []string {
	return []string{
		CommandMeminfo, CommandCPUStat, CommandCPUPSI, CommandMemoryPSI, CommandDiskPSI,
		CommandDiskstats, CommandNetdev, CommandDF, CommandCgroup, CommandMariaRSS,
	}
}

type Runner interface {
	Run(context.Context, string) ([]byte, error)
}

type Collector struct {
	runner Runner
	nodeID string
	now    func() time.Time
}

func NewCollector(runner Runner, nodeID string, now func() time.Time) *Collector {
	return &Collector{runner: runner, nodeID: nodeID, now: now}
}

type Snapshot struct {
	CapturedAt        time.Time          `json:"captured_at"`
	NodeID            string             `json:"node_id"`
	Memory            Memory             `json:"memory"`
	CPU               CPU                `json:"cpu"`
	CPUPressure       Pressure           `json:"cpu_pressure"`
	MemoryPressure    Pressure           `json:"memory_pressure"`
	DiskPressure      Pressure           `json:"disk_pressure"`
	Disks             map[string]Disk    `json:"disks"`
	Networks          map[string]Network `json:"networks"`
	Filesystems       []Filesystem       `json:"filesystems"`
	CgroupMemoryLimit uint64             `json:"cgroup_memory_limit_bytes"`
	MariaDBRSS        uint64             `json:"mariadb_rss_bytes"`
	QualityFlags      []string           `json:"quality_flags,omitempty"`
}

func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	snapshot := Snapshot{CapturedAt: c.now().UTC(), NodeID: c.nodeID}
	success := 0
	run := func(name, command string, parse func([]byte) error) {
		body, err := c.runner.Run(ctx, command)
		if err == nil {
			err = parse(body)
		}
		if err != nil {
			snapshot.QualityFlags = append(snapshot.QualityFlags, name+":"+qualityMessage(err))
			return
		}
		success++
	}
	run("meminfo", CommandMeminfo, func(body []byte) error {
		value, err := ParseMeminfo(bytes.NewReader(body))
		snapshot.Memory = value
		return err
	})
	run("cpu_stat", CommandCPUStat, func(body []byte) error {
		value, err := ParseCPUStat(bytes.NewReader(body))
		snapshot.CPU = value
		return err
	})
	run("cpu_psi", CommandCPUPSI, func(body []byte) error {
		value, err := ParsePressure(bytes.NewReader(body))
		snapshot.CPUPressure = value
		return err
	})
	run("memory_psi", CommandMemoryPSI, func(body []byte) error {
		value, err := ParsePressure(bytes.NewReader(body))
		snapshot.MemoryPressure = value
		return err
	})
	run("disk_psi", CommandDiskPSI, func(body []byte) error {
		value, err := ParsePressure(bytes.NewReader(body))
		snapshot.DiskPressure = value
		return err
	})
	run("diskstats", CommandDiskstats, func(body []byte) error {
		value, err := ParseDiskstats(bytes.NewReader(body))
		snapshot.Disks = value
		return err
	})
	run("netdev", CommandNetdev, func(body []byte) error {
		value, err := ParseNetdev(bytes.NewReader(body))
		snapshot.Networks = value
		return err
	})
	run("df", CommandDF, func(body []byte) error {
		value, err := ParseDF(bytes.NewReader(body))
		snapshot.Filesystems = value
		return err
	})
	run("cgroup", CommandCgroup, func(body []byte) error {
		value := strings.TrimSpace(string(body))
		if value == "max" {
			snapshot.CgroupMemoryLimit = 0
			return nil
		}
		parsed, err := strconv.ParseUint(value, 10, 64)
		snapshot.CgroupMemoryLimit = parsed
		return err
	})
	run("mariadb_rss", CommandMariaRSS, func(body []byte) error {
		var total uint64
		for _, field := range strings.Fields(string(body)) {
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return err
			}
			total += value * 1024
		}
		if total == 0 {
			return fmt.Errorf("mariadbd process not found")
		}
		snapshot.MariaDBRSS = total
		return nil
	})
	if success == 0 {
		return Snapshot{}, fmt.Errorf("all host metric sources failed")
	}
	return snapshot, nil
}

func qualityMessage(err error) string {
	message := strings.TrimSpace(err.Error())
	message = strings.ReplaceAll(message, " ", "_")
	message = strings.ReplaceAll(message, ":", "_")
	if len(message) > 80 {
		message = message[:80]
	}
	return message
}
