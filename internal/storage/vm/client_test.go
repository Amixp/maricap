package vm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
	"github.com/amixp/maricap/internal/storage/vm"
	"github.com/golang/snappy"
	"github.com/prometheus/prometheus/prompb"
)

func TestPushUsesPrometheusRemoteWriteContract(t *testing.T) {
	var captured prompb.WriteRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/write" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Content-Encoding") != "snappy" {
			t.Errorf("content encoding = %s", r.Header.Get("Content-Encoding"))
		}
		body, _ := io.ReadAll(r.Body)
		decoded, err := snappy.Decode(nil, body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := captured.Unmarshal(decoded); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client, err := vm.New(vm.Options{BaseURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC)
	if err := client.Push(context.Background(), []model.MetricSample{{
		Timestamp: ts, Cluster: "prod", Node: "db1", Name: "maricap_mysql_threads_connected",
		Value: 42, Labels: map[string]string{"role": "write"},
	}}); err != nil {
		t.Fatal(err)
	}
	if len(captured.Timeseries) != 1 || len(captured.Timeseries[0].Samples) != 1 {
		t.Fatalf("write request = %+v", captured)
	}
	labels := make(map[string]string)
	for _, label := range captured.Timeseries[0].Labels {
		labels[label.Name] = label.Value
	}
	for name, want := range map[string]string{
		"__name__": "maricap_mysql_threads_connected", "cluster": "prod", "node": "db1", "role": "write",
	} {
		if labels[name] != want {
			t.Fatalf("label %s = %q, want %q; labels=%v", name, labels[name], want, labels)
		}
	}
	if captured.Timeseries[0].Samples[0].Timestamp != ts.UnixMilli() {
		t.Fatalf("timestamp = %d", captured.Timeseries[0].Samples[0].Timestamp)
	}
}

func TestQueryRangeDecodesMatrix(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("query"); got != `{__name__="metric",cluster="prod"}` {
			t.Errorf("query = %s", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "matrix",
				"result": []any{map[string]any{
					"metric": map[string]string{"__name__": "metric", "cluster": "prod", "node": "db1", "role": "read"},
					"values": []any{[]any{float64(1_753_060_923), "42.5"}},
				}},
			},
		})
	}))
	defer server.Close()
	client, err := vm.New(vm.Options{BaseURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.QueryRange(context.Background(), "prod", "metric", time.Unix(1_753_060_900, 0), time.Unix(1_753_061_000, 0), 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Value != 42.5 || got[0].Node != "db1" || got[0].Labels["role"] != "read" {
		t.Fatalf("samples = %+v", got)
	}
}

func TestPushReturnsBoundedVictoriaMetricsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "ingestion unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	client, err := vm.New(vm.Options{BaseURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Push(context.Background(), []model.MetricSample{{Timestamp: time.Now(), Cluster: "p", Node: "n", Name: "m"}}); err == nil {
		t.Fatal("Push() error = nil, want HTTP error")
	}
}
