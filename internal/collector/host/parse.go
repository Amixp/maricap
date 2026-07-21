package host

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Memory struct {
	Total     uint64 `json:"total_bytes"`
	Available uint64 `json:"available_bytes"`
	SwapTotal uint64 `json:"swap_total_bytes"`
	SwapFree  uint64 `json:"swap_free_bytes"`
	SwapUsed  uint64 `json:"swap_used_bytes"`
}

func ParseMeminfo(reader io.Reader) (Memory, error) {
	values := make(map[string]uint64)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return Memory{}, fmt.Errorf("parse meminfo %s: %w", fields[0], err)
		}
		if len(fields) >= 3 && strings.EqualFold(fields[2], "kB") {
			value *= 1024
		}
		values[strings.TrimSuffix(fields[0], ":")] = value
	}
	if err := scanner.Err(); err != nil {
		return Memory{}, err
	}
	if values["MemTotal"] == 0 || values["MemAvailable"] == 0 {
		return Memory{}, fmt.Errorf("meminfo is missing MemTotal or MemAvailable")
	}
	return Memory{
		Total:     values["MemTotal"],
		Available: values["MemAvailable"],
		SwapTotal: values["SwapTotal"],
		SwapFree:  values["SwapFree"],
		SwapUsed:  values["SwapTotal"] - values["SwapFree"],
	}, nil
}

type CPU struct {
	Total uint64 `json:"total_ticks"`
	Busy  uint64 `json:"busy_ticks"`
	Cores int    `json:"cores"`
}

func ParseCPUStat(reader io.Reader) (CPU, error) {
	var result CPU
	found := false
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if strings.HasPrefix(fields[0], "cpu") && fields[0] != "cpu" {
			if _, err := strconv.Atoi(strings.TrimPrefix(fields[0], "cpu")); err == nil {
				result.Cores++
			}
			continue
		}
		if fields[0] != "cpu" {
			continue
		}
		if len(fields) < 9 {
			return CPU{}, fmt.Errorf("aggregate cpu line has %d fields", len(fields))
		}
		values := make([]uint64, 0, len(fields)-1)
		for _, field := range fields[1:] {
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return CPU{}, fmt.Errorf("parse cpu stat: %w", err)
			}
			values = append(values, value)
		}
		var total uint64
		for _, value := range values {
			total += value
		}
		idle := values[3] + values[4]
		result.Total, result.Busy = total, total-idle
		found = true
	}
	if err := scanner.Err(); err != nil {
		return CPU{}, err
	}
	if !found {
		return CPU{}, fmt.Errorf("aggregate cpu line not found")
	}
	return result, nil
}

type Pressure struct {
	SomeAvg10 float64 `json:"some_avg10"`
	FullAvg10 float64 `json:"full_avg10"`
	SomeTotal uint64  `json:"some_total"`
	FullTotal uint64  `json:"full_total"`
}

func ParsePressure(reader io.Reader) (Pressure, error) {
	var result Pressure
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		values := make(map[string]string)
		for _, field := range fields[1:] {
			key, value, ok := strings.Cut(field, "=")
			if ok {
				values[key] = value
			}
		}
		avg10, err := strconv.ParseFloat(values["avg10"], 64)
		if err != nil {
			return Pressure{}, fmt.Errorf("parse PSI avg10: %w", err)
		}
		total, err := strconv.ParseUint(values["total"], 10, 64)
		if err != nil {
			return Pressure{}, fmt.Errorf("parse PSI total: %w", err)
		}
		switch fields[0] {
		case "some":
			result.SomeAvg10, result.SomeTotal = avg10, total
		case "full":
			result.FullAvg10, result.FullTotal = avg10, total
		}
	}
	return result, scanner.Err()
}

type Disk struct {
	Reads          uint64 `json:"reads"`
	SectorsRead    uint64 `json:"sectors_read"`
	ReadMillis     uint64 `json:"read_millis"`
	Writes         uint64 `json:"writes"`
	SectorsWritten uint64 `json:"sectors_written"`
	WriteMillis    uint64 `json:"write_millis"`
	InProgress     uint64 `json:"in_progress"`
	IOMillis       uint64 `json:"io_millis"`
	WeightedMillis uint64 `json:"weighted_millis"`
}

func ParseDiskstats(reader io.Reader) (map[string]Disk, error) {
	result := make(map[string]Disk)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 14 {
			continue
		}
		value := func(index int) (uint64, error) { return strconv.ParseUint(fields[index], 10, 64) }
		indices := []int{3, 5, 6, 7, 9, 10, 11, 12, 13}
		parsed := make([]uint64, len(indices))
		for i, index := range indices {
			var err error
			parsed[i], err = value(index)
			if err != nil {
				return nil, fmt.Errorf("parse diskstats for %s: %w", fields[2], err)
			}
		}
		result[fields[2]] = Disk{
			Reads: parsed[0], SectorsRead: parsed[1], ReadMillis: parsed[2],
			Writes: parsed[3], SectorsWritten: parsed[4], WriteMillis: parsed[5],
			InProgress: parsed[6], IOMillis: parsed[7], WeightedMillis: parsed[8],
		}
	}
	return result, scanner.Err()
}

type Network struct {
	ReceiveBytes    uint64 `json:"receive_bytes"`
	ReceivePackets  uint64 `json:"receive_packets"`
	ReceiveErrors   uint64 `json:"receive_errors"`
	ReceiveDrops    uint64 `json:"receive_drops"`
	TransmitBytes   uint64 `json:"transmit_bytes"`
	TransmitPackets uint64 `json:"transmit_packets"`
	TransmitErrors  uint64 `json:"transmit_errors"`
	TransmitDrops   uint64 `json:"transmit_drops"`
}

func ParseNetdev(reader io.Reader) (map[string]Network, error) {
	result := make(map[string]Network)
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.Contains(line, ":") {
			continue
		}
		name, values, _ := strings.Cut(line, ":")
		fields := strings.Fields(values)
		if len(fields) < 16 {
			continue
		}
		indexes := []int{0, 1, 2, 3, 8, 9, 10, 11}
		parsed := make([]uint64, len(indexes))
		for i, index := range indexes {
			value, err := strconv.ParseUint(fields[index], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse netdev for %s: %w", strings.TrimSpace(name), err)
			}
			parsed[i] = value
		}
		result[strings.TrimSpace(name)] = Network{
			ReceiveBytes: parsed[0], ReceivePackets: parsed[1], ReceiveErrors: parsed[2], ReceiveDrops: parsed[3],
			TransmitBytes: parsed[4], TransmitPackets: parsed[5], TransmitErrors: parsed[6], TransmitDrops: parsed[7],
		}
	}
	return result, scanner.Err()
}

type Filesystem struct {
	Device     string `json:"device"`
	Size       uint64 `json:"size_bytes"`
	Used       uint64 `json:"used_bytes"`
	Available  uint64 `json:"available_bytes"`
	Mountpoint string `json:"mountpoint"`
}

func ParseDF(reader io.Reader) ([]Filesystem, error) {
	var result []Filesystem
	scanner := bufio.NewScanner(reader)
	first := true
	for scanner.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 6 {
			continue
		}
		size, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return nil, err
		}
		used, err := strconv.ParseUint(fields[2], 10, 64)
		if err != nil {
			return nil, err
		}
		available, err := strconv.ParseUint(fields[3], 10, 64)
		if err != nil {
			return nil, err
		}
		result = append(result, Filesystem{
			Device: fields[0], Size: size, Used: used, Available: available,
			Mountpoint: strings.Join(fields[5:], " "),
		})
	}
	return result, scanner.Err()
}
