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

package legacy

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"

	k8stypes "k8s.io/apimachinery/pkg/types"

	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/datalayer"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
	testutils "github.com/llm-d/llm-d-router/test/utils"
)

// The expected values below are those of the removed upstream code's own tests (filter_test.go at ea23709b^: "least queuing", "least kv
// cache", TestLoRASoftAffinityDistribution, TestDecisionTreeFilterFactory) and the removed code's rules, hand-evaluated here.

func ep(name string, m datalayer.Metrics) scheduling.Endpoint {
	return scheduling.NewEndpoint(&datalayer.EndpointMetadata{ID: k8stypes.NamespacedName{Name: name, Namespace: "default"}}, &m, datalayer.NewAttributes())
}

func names(eps []scheduling.Endpoint) []string {
	out := []string{}
	for _, e := range eps {
		out = append(out, e.GetMetadata().ID.Name)
	}
	return out
}

func queues(qs ...int) []scheduling.Endpoint {
	var out []scheduling.Endpoint
	for i, q := range qs {
		out = append(out, ep(string(rune('a'+i)), datalayer.Metrics{WaitingQueueSize: q}))
	}
	return out
}

func TestLowQueueKeepsEndpointsAtOrBelowTheThreshold(t *testing.T) {
	f := NewLowQueueFilter(128)
	got := names(f.Filter(context.Background(), nil, queues(0, 127, 128, 129, 5000)))
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v (the threshold itself passes)", got, want)
	}
	if got := f.Filter(context.Background(), nil, queues(129, 130)); len(got) != 0 {
		t.Errorf("every endpoint over the threshold must be dropped, kept %v", names(got))
	}
}

func TestLowQueueFactoryDefaultsAndReadsTheThreshold(t *testing.T) {
	for _, c := range []struct {
		params string
		keep   []string
	}{{"", []string{"a", "b"}}, {`{"threshold": 1}`, []string{"a"}}} {
		var dec *json.Decoder
		if c.params != "" {
			dec = json.NewDecoder(bytes.NewReader([]byte(c.params)))
		}
		p, err := LowQueueFilterFactory("q", dec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := names(p.(scheduling.Filter).Filter(context.Background(), nil, queues(0, 128, 129))); !reflect.DeepEqual(got, c.keep) {
			t.Errorf("params %q kept %v, want %v", c.params, got, c.keep)
		}
		if p.TypedName() != (plugin.TypedName{Type: LowQueueFilterType, Name: "q"}) {
			t.Errorf("typed name %+v", p.TypedName())
		}
	}
	if _, err := LowQueueFilterFactory("q", json.NewDecoder(bytes.NewReader([]byte(`{"threshold": "x"}`))), nil); err == nil {
		t.Error("a threshold that is not a number is an error")
	}
}

func TestLeastQueueKeepsTheFirstRangeOfTheQueueSpread(t *testing.T) {
	f := NewLeastQueueFilter()
	if got := f.Filter(context.Background(), nil, nil); len(got) != 0 {
		t.Errorf("empty input kept %v", names(got))
	}
	// queues 0, 3, 10: the range 10 over 3 endpoints is 3 (integer division), so the first range is [0, 3]
	if got, want := names(f.Filter(context.Background(), nil, queues(0, 3, 10))), []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
	// equal queues: every endpoint is in the first range
	if got := names(f.Filter(context.Background(), nil, queues(7, 7, 7))); len(got) != 3 {
		t.Errorf("equal queues kept %v", got)
	}
}

func TestLeastKVCacheKeepsTheFirstRangeOfTheUsageSpread(t *testing.T) {
	f := NewLeastKVCacheFilter()
	usage := func(us ...float64) []scheduling.Endpoint {
		var out []scheduling.Endpoint
		for i, u := range us {
			out = append(out, ep(string(rune('a'+i)), datalayer.Metrics{KVCacheUsagePercent: u}))
		}
		return out
	}
	if got := f.Filter(context.Background(), nil, nil); len(got) != 0 {
		t.Errorf("empty input kept %v", names(got))
	}
	// usage 0, 0.3, 1.0: the range 1.0 over 3 endpoints is 0.333, so the first range is [0, 0.333]
	if got, want := names(f.Filter(context.Background(), nil, usage(0, 0.3, 1.0))), []string{"a", "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

// With the removed test's setup: one endpoint holding the target adapter and one with room for it, the affinity group is returned with
// probability equal to the threshold.
func TestLoraAffinityReturnsTheAffinityGroupWithTheThresholdProbability(t *testing.T) {
	const n = 10000
	f := NewLoraAffinityFilter(0.75)
	req := &scheduling.InferenceRequest{TargetModel: "adapter"}
	eps := []scheduling.Endpoint{
		ep("affinity", datalayer.Metrics{MaxActiveModels: 2, ActiveModels: map[string]int{"adapter": 1}}),
		ep("available", datalayer.Metrics{MaxActiveModels: 2, ActiveModels: map[string]int{}}),
	}
	aff := 0
	for range n {
		got := f.Filter(context.Background(), req, eps)
		if len(got) != 1 {
			t.Fatalf("one group must be returned, got %v", names(got))
		}
		if got[0].GetMetadata().ID.Name == "affinity" {
			aff++
		}
	}
	if p := float64(aff) / n; p < 0.70 || p > 0.80 {
		t.Errorf("the affinity group was returned %.3f of the time, want 0.75 within 0.05", p)
	}
}

func TestLoraAffinityGroupsAndFallbacks(t *testing.T) {
	f := NewLoraAffinityFilter(0.999)
	req := &scheduling.InferenceRequest{TargetModel: "adapter"}
	full := ep("full", datalayer.Metrics{MaxActiveModels: 1, ActiveModels: map[string]int{"other": 1}})
	room := ep("room", datalayer.Metrics{MaxActiveModels: 2})
	waiting := ep("waiting", datalayer.Metrics{MaxActiveModels: 1, WaitingModels: map[string]int{"adapter": 1}})
	if got := names(f.Filter(context.Background(), req, []scheduling.Endpoint{full, room})); !reflect.DeepEqual(got, []string{"room"}) {
		t.Errorf("only the endpoint with room is a candidate when none holds the adapter: %v", got)
	}
	if got := names(f.Filter(context.Background(), req, []scheduling.Endpoint{full, waiting})); !reflect.DeepEqual(got, []string{"waiting"}) {
		t.Errorf("an endpoint with the adapter waiting has affinity: %v", got)
	}
	// no adapter metrics at all (a server that reports no max_lora): neither group, so the filter leaves nothing
	if got := f.Filter(context.Background(), req, []scheduling.Endpoint{ep("x", datalayer.Metrics{})}); len(got) != 0 {
		t.Errorf("an endpoint with no adapter capacity is in neither group: %v", names(got))
	}
}

// defaultTree is the llm-d "default" configuration's decision tree, as the benchmark's EndpointPickerConfig states it.
const defaultTree = `{"current":{"pluginRef":"low-queue-filter"},
 "nextOnSuccess":{"decisionTree":{"current":{"pluginRef":"lora-affinity-filter"},
   "nextOnSuccessOrFailure":{"decisionTree":{"current":{"pluginRef":"least-queue-filter"},
     "nextOnSuccessOrFailure":{"decisionTree":{"current":{"pluginRef":"least-kv-cache-filter"}}}}}}},
 "nextOnFailure":{"decisionTree":{"current":{"pluginRef":"least-queue-filter"},
   "nextOnSuccessOrFailure":{"decisionTree":{"current":{"pluginRef":"lora-affinity-filter"},
     "nextOnSuccessOrFailure":{"decisionTree":{"current":{"pluginRef":"least-kv-cache-filter"}}}}}}}}`

func treeHandle(t *testing.T) plugin.Handle {
	t.Helper()
	h := testutils.NewTestHandle(context.Background())
	h.AddPlugin("low-queue-filter", NewLowQueueFilter(128))
	h.AddPlugin("lora-affinity-filter", NewLoraAffinityFilter(0.999))
	h.AddPlugin("least-queue-filter", NewLeastQueueFilter())
	h.AddPlugin("least-kv-cache-filter", NewLeastKVCacheFilter())
	return h
}

func TestTheDefaultDecisionTreeChoosesAsTheBenchmarkRouterDid(t *testing.T) {
	p, err := DecisionTreeFilterFactory("low-latency-filter", json.NewDecoder(bytes.NewReader([]byte(defaultTree))), treeHandle(t))
	if err != nil {
		t.Fatal(err)
	}
	tree := p.(scheduling.Filter)
	pod := func(name string, q int, kv float64) scheduling.Endpoint {
		return ep(name, datalayer.Metrics{WaitingQueueSize: q, KVCacheUsagePercent: kv, MaxActiveModels: 0})
	}
	req := &scheduling.InferenceRequest{TargetModel: "m"}
	// Success path (some queue at most 128): low-queue keeps b and c; the lora filter, with no adapter capacity, leaves nothing and
	// passes its input on; least-queue over (b 2, c 5): range 3 over 2 endpoints is 1, keeps b; least-kv keeps b.
	got := names(tree.Filter(context.Background(), req, []scheduling.Endpoint{pod("a", 500, 0.1), pod("b", 2, 0.9), pod("c", 5, 0.1)}))
	if !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("success path chose %v, want [b]", got)
	}
	// Failure path (every queue above 128): least-queue over all (200, 210, 400): range 200 over 3 is 66, keeps a and b; lora passes the
	// input on; least-kv over (a 0.5, b 0.2): range 0.3 over 2 is 0.15, keeps b.
	got = names(tree.Filter(context.Background(), req, []scheduling.Endpoint{pod("a", 200, 0.5), pod("b", 210, 0.2), pod("c", 400, 0.1)}))
	if !reflect.DeepEqual(got, []string{"b"}) {
		t.Errorf("failure path chose %v, want [b]", got)
	}
	if p.TypedName().Type != LowQueueFilterType {
		t.Errorf("a tree takes its current filter's type, got %+v", p.TypedName())
	}
}

func TestDecisionTreeFactoryRefusesWhatTheRemovedFactoryRefused(t *testing.T) {
	h := treeHandle(t)
	for name, params := range map[string]string{
		"both":       `{"current":{"pluginRef":"low-queue-filter","decisionTree":{"current":{"pluginRef":"least-queue-filter"}}}}`,
		"none":       `{"current":{}}`,
		"undefined":  `{"current":{"pluginRef":"nowhere"}}`,
		"no current": `{}`,
		"bad next":   `{"current":{"pluginRef":"low-queue-filter"},"nextOnFailure":{"pluginRef":"nowhere"}}`,
	} {
		if _, err := DecisionTreeFilterFactory("t", json.NewDecoder(bytes.NewReader([]byte(params))), h); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := DecisionTreeFilterFactory("t", json.NewDecoder(bytes.NewReader([]byte(`{"current":{"pluginRef":"low-queue-filter"}}`))), h); err != nil {
		t.Errorf("a valid tree was refused: %v", err)
	}
}
