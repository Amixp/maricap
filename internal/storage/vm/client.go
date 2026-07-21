package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/amixp/maricap/internal/model"
	"github.com/golang/snappy"
	"github.com/prometheus/prometheus/prompb"
)

type Options struct {
	BaseURL     string
	Username    string
	Password    string
	BearerToken string
	HTTPClient  *http.Client
}

type Client struct {
	baseURL     string
	username    string
	password    string
	bearerToken string
	httpClient  *http.Client
}

func New(options Options) (*Client, error) {
	parsed, err := url.Parse(options.BaseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid VictoriaMetrics URL %q", options.BaseURL)
	}
	if options.HTTPClient == nil {
		options.HTTPClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		baseURL: strings.TrimRight(options.BaseURL, "/"), username: options.Username,
		password: options.Password, bearerToken: options.BearerToken, httpClient: options.HTTPClient,
	}, nil
}

func (c *Client) Push(ctx context.Context, samples []model.MetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	timeseries := make(map[string]*prompb.TimeSeries)
	for _, sample := range samples {
		labels := labelsFor(sample)
		key := labelKey(labels)
		series := timeseries[key]
		if series == nil {
			series = &prompb.TimeSeries{Labels: labels}
			timeseries[key] = series
		}
		series.Samples = append(series.Samples, prompb.Sample{Value: sample.Value, Timestamp: sample.Timestamp.UTC().UnixMilli()})
	}
	requestBody := prompb.WriteRequest{Timeseries: make([]prompb.TimeSeries, 0, len(timeseries))}
	keys := make([]string, 0, len(timeseries))
	for key := range timeseries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		series := timeseries[key]
		sort.Slice(series.Samples, func(i, j int) bool { return series.Samples[i].Timestamp < series.Samples[j].Timestamp })
		requestBody.Timeseries = append(requestBody.Timeseries, *series)
	}
	protobuf, err := requestBody.Marshal()
	if err != nil {
		return fmt.Errorf("marshal remote-write request: %w", err)
	}
	body := snappy.Encode(nil, protobuf)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/write", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-protobuf")
	request.Header.Set("Content-Encoding", "snappy")
	request.Header.Set("X-Prometheus-Remote-Write-Version", "0.1.0")
	c.authorize(request)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("VictoriaMetrics remote-write: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("VictoriaMetrics remote-write returned %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	return nil
}

func labelsFor(sample model.MetricSample) []prompb.Label {
	values := make(map[string]string, len(sample.Labels)+3)
	for name, value := range sample.Labels {
		values[name] = value
	}
	values["__name__"] = sample.Name
	values["cluster"] = sample.Cluster
	values["node"] = sample.Node
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	labels := make([]prompb.Label, 0, len(names))
	for _, name := range names {
		labels = append(labels, prompb.Label{Name: name, Value: values[name]})
	}
	return labels
}

func labelKey(labels []prompb.Label) string {
	var result strings.Builder
	for _, label := range labels {
		result.WriteString(label.Name)
		result.WriteByte(0)
		result.WriteString(label.Value)
		result.WriteByte(0xff)
	}
	return result.String()
}

func (c *Client) authorize(request *http.Request) {
	if c.bearerToken != "" {
		request.Header.Set("Authorization", "Bearer "+c.bearerToken)
		return
	}
	if c.username != "" {
		request.SetBasicAuth(c.username, c.password)
	}
}

func (c *Client) QueryRange(ctx context.Context, cluster, name string, from, to time.Time, _ time.Duration) ([]model.MetricSample, error) {
	parameters := url.Values{}
	parameters.Add("match[]", fmt.Sprintf("{__name__=%q,cluster=%q}", name, cluster))
	parameters.Set("start", strconv.FormatFloat(float64(from.UTC().UnixNano())/1e9, 'f', 3, 64))
	parameters.Set("end", strconv.FormatFloat(float64(to.UTC().UnixNano())/1e9, 'f', 3, 64))
	parameters.Set("max_rows_per_line", "10000")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/export?"+parameters.Encode(), nil)
	if err != nil {
		return nil, err
	}
	c.authorize(request)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("VictoriaMetrics raw export: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, fmt.Errorf("VictoriaMetrics raw export returned %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	var samples []model.MetricSample
	decoder := json.NewDecoder(io.LimitReader(response.Body, 32<<20))
	for {
		var series struct {
			Metric     map[string]string `json:"metric"`
			Values     []float64         `json:"values"`
			Timestamps []int64           `json:"timestamps"`
		}
		if err := decoder.Decode(&series); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode VictoriaMetrics raw export: %w", err)
		}
		if len(series.Values) != len(series.Timestamps) {
			return nil, fmt.Errorf("VictoriaMetrics raw export has %d values and %d timestamps", len(series.Values), len(series.Timestamps))
		}
		labels := make(map[string]string)
		for label, value := range series.Metric {
			if label != "__name__" && label != "cluster" && label != "node" {
				labels[label] = value
			}
		}
		for index, value := range series.Values {
			samples = append(samples, model.MetricSample{
				Timestamp: time.UnixMilli(series.Timestamps[index]).UTC(),
				Cluster:   series.Metric["cluster"], Node: series.Metric["node"],
				Name: series.Metric["__name__"], Value: value, Labels: cloneLabels(labels),
			})
		}
	}
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].Timestamp.Equal(samples[j].Timestamp) {
			return samples[i].Node < samples[j].Node
		}
		return samples[i].Timestamp.Before(samples[j].Timestamp)
	})
	return samples, nil
}

func cloneLabels(labels map[string]string) map[string]string {
	result := make(map[string]string, len(labels))
	for name, value := range labels {
		result[name] = value
	}
	return result
}
