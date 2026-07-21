package vm

import (
	"bytes"
	"context"
	"encoding/json"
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

func (c *Client) QueryRange(ctx context.Context, cluster, name string, from, to time.Time, step time.Duration) ([]model.MetricSample, error) {
	parameters := url.Values{}
	parameters.Set("query", fmt.Sprintf("{__name__=%q,cluster=%q}", name, cluster))
	parameters.Set("start", strconv.FormatFloat(float64(from.UTC().UnixNano())/1e9, 'f', 3, 64))
	parameters.Set("end", strconv.FormatFloat(float64(to.UTC().UnixNano())/1e9, 'f', 3, 64))
	parameters.Set("step", strconv.FormatFloat(step.Seconds(), 'f', -1, 64))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v1/query_range?"+parameters.Encode(), nil)
	if err != nil {
		return nil, err
	}
	c.authorize(request)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("VictoriaMetrics query_range: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, fmt.Errorf("VictoriaMetrics query_range returned %d: %s", response.StatusCode, strings.TrimSpace(string(message)))
	}
	var payload struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string `json:"metric"`
				Values [][]any           `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode VictoriaMetrics response: %w", err)
	}
	if payload.Status != "success" || payload.Data.ResultType != "matrix" {
		return nil, fmt.Errorf("VictoriaMetrics query failed: %s", payload.Error)
	}
	var samples []model.MetricSample
	for _, series := range payload.Data.Result {
		labels := make(map[string]string)
		for label, value := range series.Metric {
			if label != "__name__" && label != "cluster" && label != "node" {
				labels[label] = value
			}
		}
		for _, pair := range series.Values {
			if len(pair) != 2 {
				continue
			}
			timestamp, ok := pair[0].(float64)
			if !ok {
				continue
			}
			valueText, ok := pair[1].(string)
			if !ok {
				continue
			}
			value, err := strconv.ParseFloat(valueText, 64)
			if err != nil {
				return nil, fmt.Errorf("parse VictoriaMetrics sample: %w", err)
			}
			seconds, fraction := mathModf(timestamp)
			samples = append(samples, model.MetricSample{
				Timestamp: time.Unix(int64(seconds), int64(fraction*1e9)).UTC(),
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

func mathModf(value float64) (float64, float64) {
	seconds := float64(int64(value))
	return seconds, value - seconds
}

func cloneLabels(labels map[string]string) map[string]string {
	result := make(map[string]string, len(labels))
	for name, value := range labels {
		result[name] = value
	}
	return result
}
