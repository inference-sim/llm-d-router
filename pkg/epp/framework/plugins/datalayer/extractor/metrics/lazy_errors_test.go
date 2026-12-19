/*
Copyright 2026 The llm-d Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package metrics

import (
	"fmt"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"google.golang.org/protobuf/proto"

	sourcemetrics "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/source/metrics"
)

// TestLazyErrors_TextIsFmts: the errors made without formatting read exactly as the
// fmt.Errorf ones they replace, for an absent family and for no matching series, with and
// without a rank filter.
func TestLazyErrors_TextIsFmts(t *testing.T) {
	spec := &Spec{Name: "vllm:num_requests_waiting", Labels: map[string]string{"a": "1"}, NotLabels: map[string]string{"b": "2"}}
	_, err := spec.aggregateMetric(sourcemetrics.PrometheusMetricMap{}, aggregateSum, rankFilter{})
	if want := fmt.Sprintf("metric family %q not found", spec.Name); err == nil || err.Error() != want {
		t.Fatalf("absent family: %v, want %q", err, want)
	}
	families := sourcemetrics.PrometheusMetricMap{spec.Name: {
		Name: proto.String(spec.Name), Type: dto.MetricType_GAUGE.Enum(),
		Metric: []*dto.Metric{{Gauge: &dto.Gauge{Value: proto.Float64(1)}}},
	}}
	for _, rank := range []rankFilter{{}, {label: "engine", value: "3"}} {
		_, err := spec.aggregateMetric(families, aggregateSum, rank)
		want := fmt.Sprintf("no matching metric found for %q with labels %v and excluded label values %v", spec.Name, spec.Labels, spec.NotLabels)
		if rank.label != "" {
			want += fmt.Sprintf(" for %s=%q", rank.label, rank.value)
		}
		if err == nil || err.Error() != want {
			t.Fatalf("no match (rank %+v): %v, want %q", rank, err, want)
		}
	}
}
