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
	"context"
	"encoding/json"
	"math"

	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
)

// LeastKVCacheFilterType is the registered name of the least-KV-cache filter.
const LeastKVCacheFilterType = "least-kv-cache-filter"

var _ scheduling.Filter = &LeastKVCacheFilter{}

// LeastKVCacheFilterFactory defines the factory function for LeastKVCacheFilter.
// Ported from kubernetes-sigs/gateway-api-inference-extension, as carried in this repository's history at commit ea23709b^ (the parent of
// "Deprecate legacy filters", ea23709b), pkg/epp/scheduling/framework/plugins/filter/least_kvcache_filter.go lines 37-90. The decision rule is unchanged; the plugin
// interfaces are this repository's current ones.
func LeastKVCacheFilterFactory(name string, _ *json.Decoder, _ plugin.Handle) (plugin.Plugin, error) {
	return NewLeastKVCacheFilter().WithName(name), nil
}

// NewLeastKVCacheFilter initializes a new LeastKVCacheFilter and returns its pointer.
func NewLeastKVCacheFilter() *LeastKVCacheFilter {
	return &LeastKVCacheFilter{typedName: plugin.TypedName{Type: LeastKVCacheFilterType, Name: LeastKVCacheFilterType}}
}

// LeastKVCacheFilter finds the max and min KV cache usage of all endpoints, divides the whole range by the number of endpoints, and keeps
// the endpoints in the first range.
type LeastKVCacheFilter struct {
	typedName plugin.TypedName
}

// TypedName returns the type and name tuple of this plugin instance.
func (f *LeastKVCacheFilter) TypedName() plugin.TypedName { return f.typedName }

// WithName sets the name of the filter.
func (f *LeastKVCacheFilter) WithName(name string) *LeastKVCacheFilter {
	f.typedName.Name = name
	return f
}

// Filter keeps the endpoints with usage in [min, min+(max-min)/len] (least_kvcache_filter.go lines 69-90 of the removed code).
func (f *LeastKVCacheFilter) Filter(_ context.Context, _ *scheduling.InferenceRequest, endpoints []scheduling.Endpoint) []scheduling.Endpoint {
	filtered := []scheduling.Endpoint{}
	lo := math.MaxFloat64
	var hi float64
	for _, e := range endpoints {
		u := e.GetMetrics().KVCacheUsagePercent
		if u <= lo {
			lo = u
		}
		if u >= hi {
			hi = u
		}
	}
	for _, e := range endpoints {
		u := e.GetMetrics().KVCacheUsagePercent
		if u >= lo && u <= lo+(hi-lo)/float64(len(endpoints)) {
			filtered = append(filtered, e)
		}
	}
	return filtered
}
