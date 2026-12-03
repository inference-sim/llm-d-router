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

// LeastQueueFilterType is the registered name of the least-queue filter.
const LeastQueueFilterType = "least-queue-filter"

var _ scheduling.Filter = &LeastQueueFilter{}

// LeastQueueFilterFactory defines the factory function for LeastQueueFilter.
// Ported from kubernetes-sigs/gateway-api-inference-extension, as carried in this repository's history at commit ea23709b^ (the parent of
// "Deprecate legacy filters", ea23709b), pkg/epp/scheduling/framework/plugins/filter/least_queue_filter.go lines 37-91. The decision rule is unchanged; the plugin
// interfaces are this repository's current ones.
func LeastQueueFilterFactory(name string, _ *json.Decoder, _ plugin.Handle) (plugin.Plugin, error) {
	return NewLeastQueueFilter().WithName(name), nil
}

// NewLeastQueueFilter initializes a new LeastQueueFilter and returns its pointer.
func NewLeastQueueFilter() *LeastQueueFilter {
	return &LeastQueueFilter{typedName: plugin.TypedName{Type: LeastQueueFilterType, Name: LeastQueueFilterType}}
}

// LeastQueueFilter finds the max and min queue size of all endpoints, divides the whole range (max-min) by the number of endpoints, and
// keeps the endpoints that fall into the first range, so that several endpoints with similar low queues stay candidates.
type LeastQueueFilter struct {
	typedName plugin.TypedName
}

// TypedName returns the type and name tuple of this plugin instance.
func (f *LeastQueueFilter) TypedName() plugin.TypedName { return f.typedName }

// WithName sets the name of the filter.
func (f *LeastQueueFilter) WithName(name string) *LeastQueueFilter {
	f.typedName.Name = name
	return f
}

// Filter keeps the endpoints with queue in [min, min+(max-min)/len] (least_queue_filter.go lines 69-91 of the removed code; integer division).
func (f *LeastQueueFilter) Filter(_ context.Context, _ *scheduling.InferenceRequest, endpoints []scheduling.Endpoint) []scheduling.Endpoint {
	filtered := []scheduling.Endpoint{}
	lo := math.MaxInt
	hi := 0
	for _, e := range endpoints {
		q := e.GetMetrics().WaitingQueueSize
		if q <= lo {
			lo = q
		}
		if q >= hi {
			hi = q
		}
	}
	for _, e := range endpoints {
		q := e.GetMetrics().WaitingQueueSize
		if q >= lo && q <= lo+(hi-lo)/len(endpoints) {
			filtered = append(filtered, e)
		}
	}
	return filtered
}
