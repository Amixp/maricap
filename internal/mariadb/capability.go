package mariadb

import (
	"fmt"
	"strconv"
	"strings"
)

type Version struct {
	Major int `json:"major"`
	Minor int `json:"minor"`
	Patch int `json:"patch"`
}

func (v Version) AtLeast(major, minor, patch int) bool {
	if v.Major != major {
		return v.Major > major
	}
	if v.Minor != minor {
		return v.Minor > minor
	}
	return v.Patch >= patch
}

type Capabilities struct {
	Version             Version         `json:"version"`
	BufferPoolInstances bool            `json:"buffer_pool_instances"`
	BufferPoolSizeMax   bool            `json:"buffer_pool_size_max"`
	ChangeBuffer        bool            `json:"change_buffer"`
	PerformanceSchema   bool            `json:"performance_schema"`
	WSREP               bool            `json:"wsrep"`
	Dynamic             map[string]bool `json:"dynamic"`
}

func DetectCapabilities(rawVersion string, variables map[string]string) (Capabilities, error) {
	version, err := ParseVersion(rawVersion)
	if err != nil {
		return Capabilities{}, err
	}
	if version.Major < 10 || version.Major == 10 && version.Minor < 6 {
		return Capabilities{}, fmt.Errorf("MariaDB %d.%d is unsupported; minimum is 10.6", version.Major, version.Minor)
	}
	_, hasBufferMax := variables["innodb_buffer_pool_size_max"]
	changeBuffer := version.Major < 11
	performanceSchema := strings.EqualFold(variables["performance_schema"], "ON")
	wsrep := strings.EqualFold(variables["wsrep_on"], "ON") || variables["wsrep_provider"] != ""
	dynamic := map[string]bool{
		"max_connections":         true,
		"thread_cache_size":       true,
		"table_open_cache":        true,
		"max_heap_table_size":     true,
		"tmp_table_size":          true,
		"innodb_buffer_pool_size": true,
		"innodb_io_capacity":      true,
		"innodb_io_capacity_max":  true,
		"wsrep_applier_threads":   variables["wsrep_applier_threads"] != "",
		"wsrep_slave_threads":     variables["wsrep_slave_threads"] != "",
	}
	return Capabilities{
		Version:             version,
		BufferPoolInstances: false,
		BufferPoolSizeMax:   hasBufferMax,
		ChangeBuffer:        changeBuffer,
		PerformanceSchema:   performanceSchema,
		WSREP:               wsrep,
		Dynamic:             dynamic,
	}, nil
}

func ParseVersion(raw string) (Version, error) {
	base := strings.SplitN(raw, "-", 2)[0]
	parts := strings.Split(base, ".")
	if len(parts) < 2 {
		return Version{}, fmt.Errorf("invalid MariaDB version %q", raw)
	}
	values := [3]int{}
	for i := 0; i < len(parts) && i < len(values); i++ {
		value, err := strconv.Atoi(parts[i])
		if err != nil {
			return Version{}, fmt.Errorf("invalid MariaDB version %q: %w", raw, err)
		}
		values[i] = value
	}
	return Version{Major: values[0], Minor: values[1], Patch: values[2]}, nil
}
