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
	"strings"
	"testing"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"google.golang.org/protobuf/proto"
)

// TestParseMetrics_ReusedParserMatchesFresh: parseMetrics, whose parsers are recycled, returns
// what a new parser returns, family for family and error for error, over a sequence that mixes
// gauges, counters, histograms, summaries, labels and malformed inputs, so that every parse
// follows one that left state behind (including a failed one).
func TestParseMetrics_ReusedParserMatchesFresh(t *testing.T) {
	inputs := []string{
		"# TYPE a gauge\na{model_name=\"m\"} 1\n",
		"# TYPE h histogram\nh_bucket{le=\"1\"} 2\nh_bucket{le=\"+Inf\"} 3\nh_sum 4\nh_count 3\n",
		"# TYPE s summary\ns{quantile=\"0.5\"} 1\ns_sum 2\ns_count 1\n",
		"a{model_name=\"m\" 1\n", // malformed: unterminated label set
		"# TYPE c counter\nc_total{engine=\"0\"} 7\nc_total{engine=\"1\"} 8\n",
		"# TYPE a gauge\na 1\na 2\n", // duplicate series
		"",
		"# TYPE h histogram\nh_bucket{le=\"1\"} 2\nh_bucket{le=\"+Inf\"} 3\n",
		"# TYPE x gauge\nx{a=\"1\",b=\"2\"} NaN\n# TYPE y untyped\ny 1e-7\n",
	}
	for round := 0; round < 3; round++ {
		for i, in := range inputs {
			fresh := expfmt.NewTextParser(model.LegacyValidation)
			want, wantErr := fresh.TextToMetricFamilies(strings.NewReader(in))
			got, gotErr := parseMetrics(strings.NewReader(in))
			if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
				t.Fatalf("round %d input %d: error %v, want %v", round, i, gotErr, wantErr)
			}
			if len(got) != len(want) {
				t.Fatalf("round %d input %d: %d families, want %d", round, i, len(got), len(want))
			}
			for name, mf := range want {
				if !proto.Equal(got[name], mf) {
					t.Fatalf("round %d input %d: family %s = %v, want %v", round, i, name, got[name], mf)
				}
			}
		}
	}
}
