package client

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// integToken is the integration cluster's seeded API token for
// alice@test.local, an admin (core seeds/005_integ_api_token.sql).
const integToken = "lt_integ_a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b6c7d8e9f0a1b2"

// integNodeURL is node n's URL in the integration cluster, which core's
// make test-localitas-go exports.
func integNodeURL(t *testing.T, n int) string {
	t.Helper()
	name := fmt.Sprintf("INTEG_NODE%d_URL", n)
	u := os.Getenv(name)
	if u == "" {
		t.Fatalf("%s is not set: run the suite through core's make test-localitas-go", name)
	}
	return u
}

// Points written through one node of the integration cluster are read
// through the other, one series per tag set, bounded by time and tags.
func TestQueryMetrics_ReadsThroughOneNodeWhatTheOtherWrote(t *testing.T) {
	ctx := context.Background()
	writer := New(integNodeURL(t, 1)).WithToken(integToken)
	reader := New(integNodeURL(t, 2)).WithToken(integToken)
	metric := fmt.Sprintf("sdk.go.query_%d", time.Now().UnixNano())
	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	accepted, err := writer.IngestMetrics(ctx, []MetricPoint{
		{Name: metric, Value: 1.5, Type: "gauge", Tags: map[string]string{"host": "a"}, Timestamp: &at},
		{Name: metric, Value: 2.5, Type: "gauge", Tags: map[string]string{"host": "b"}, Timestamp: &at},
	})
	if err != nil || accepted != 2 {
		t.Fatalf("IngestMetrics = %d, %v; want 2 accepted", accepted, err)
	}

	series, err := reader.QueryMetrics(ctx, metric, MetricsQuery{From: at.Add(-5 * time.Minute), To: at.Add(5 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]float64{}
	for _, s := range series {
		for _, p := range s.Points {
			got[s.Tags["host"]] = append(got[s.Tags["host"]], p.Value)
			if !p.Timestamp.Equal(at) {
				t.Errorf("%s's point is at %s, want %s", s.Tags["host"], p.Timestamp, at)
			}
		}
	}
	if len(got) != 2 || !slices.Equal(got["a"], []float64{1.5}) || !slices.Equal(got["b"], []float64{2.5}) {
		t.Fatalf("QueryMetrics = %v, want host a's 1.5 and host b's 2.5", got)
	}

	onlyB, err := reader.QueryMetrics(ctx, metric, MetricsQuery{From: at.Add(-5 * time.Minute), Tags: map[string]string{"host": "b"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyB) != 1 || onlyB[0].Metric != metric || onlyB[0].Tags["host"] != "b" || len(onlyB[0].Points) != 1 || onlyB[0].Points[0].Value != 2.5 {
		t.Fatalf("QueryMetrics with host:b = %+v, want host b's one point", onlyB)
	}

	later, err := reader.QueryMetrics(ctx, metric, MetricsQuery{From: at.Add(time.Minute)})
	if err != nil || len(later) != 0 {
		t.Fatalf("QueryMetrics after the points = %+v, %v; want none", later, err)
	}
}
