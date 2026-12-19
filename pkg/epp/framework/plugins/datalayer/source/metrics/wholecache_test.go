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
)

func init() { wholeCacheOff = true } // the familyCache tests count fresh parses

// TestWholeCache_SameAsParse: with the whole-text cache on, every parse of a sequence that
// repeats, changes and breaks pages returns what a plain parse returns (families and error),
// a repeated page is served from the cache, and a caller's change to a returned map does not
// reach the next scrape of the same page.
func TestWholeCache_SameAsParse(t *testing.T) {
	wholeCacheOff = false
	t.Cleanup(func() { wholeCacheOff = true })
	pages := []string{highLabelPage("5330"), highLabelPage("5330"), highLabelPage("17"),
		"a{model_name=\"m\" 1\n", highLabelPage("5330"), "a{model_name=\"m\" 1\n", highLabelPage("17")}
	for name, parse := range parsers(t) {
		var prev PrometheusMetricMap
		for i, page := range pages {
			got, err := parse(strings.NewReader(page))
			_, wantErr := parseMetrics(strings.NewReader(page))
			if fmt.Sprint(err) != fmt.Sprint(wantErr) {
				t.Fatalf("%s page %d: error %v, want %v", name, i, err, wantErr)
			}
			if err != nil {
				continue
			}
			requireSameAsPlainParse(t, page, got)
			want, _ := parseMetrics(strings.NewReader(page))
			if name == "whole" && len(got) != len(want) {
				t.Fatalf("%s page %d: %d families, want %d", name, i, len(got), len(want))
			}
			if i == 1 && got["vllm:num_requests_running"] != prev["vllm:num_requests_running"] {
				t.Fatalf("%s: a repeated page was parsed again", name)
			}
			for k := range got { // a caller's edit must not reach the cache
				got[k] = nil
			}
			again, _ := parse(strings.NewReader(page))
			for k, f := range again {
				if f == nil {
					t.Fatalf("%s page %d: family %s cleared by a caller's edit", name, i, k)
				}
			}
			prev = again
		}
	}
}
