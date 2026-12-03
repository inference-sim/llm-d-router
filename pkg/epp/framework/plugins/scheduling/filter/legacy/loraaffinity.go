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
	"fmt"

	"github.com/llm-d/llm-d-router/pkg/common/hosting"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
)

const (
	// LoraAffinityFilterType is the registered name of the LoRA affinity filter.
	LoraAffinityFilterType = "lora-affinity-filter"
	// DefaultLoraAffinityThreshold is the threshold used when the configuration states none.
	DefaultLoraAffinityThreshold = 0.999
)

type loraAffinityFilterParameters struct {
	Threshold float64 `json:"threshold"`
}

var _ scheduling.Filter = &LoraAffinityFilter{}

// LoraAffinityFilterFactory defines the factory function for LoraAffinityFilter.
// Ported from kubernetes-sigs/gateway-api-inference-extension, as carried in this repository's history at commit ea23709b^ (the parent of
// "Deprecate legacy filters", ea23709b), pkg/epp/scheduling/framework/plugins/filter/lora_affinity_filter.go lines 36-121. The decision rule is unchanged; the plugin
// interfaces are this repository's current ones.
func LoraAffinityFilterFactory(name string, rawParameters *json.Decoder, _ plugin.Handle) (plugin.Plugin, error) {
	parameters := loraAffinityFilterParameters{Threshold: DefaultLoraAffinityThreshold}
	if rawParameters != nil {
		if err := rawParameters.Decode(&parameters); err != nil {
			return nil, fmt.Errorf("failed to parse the parameters of the '%s' filter - %w", LoraAffinityFilterType, err)
		}
	}
	return NewLoraAffinityFilter(parameters.Threshold).WithName(name), nil
}

// NewLoraAffinityFilter initializes a new LoraAffinityFilter and returns its pointer.
func NewLoraAffinityFilter(threshold float64) *LoraAffinityFilter {
	return &LoraAffinityFilter{
		typedName:             plugin.TypedName{Type: LoraAffinityFilterType, Name: LoraAffinityFilterType},
		loraAffinityThreshold: threshold,
	}
}

// LoraAffinityFilter prefers endpoints that already hold the request's target adapter, and, with probability 1 - threshold, picks among the
// endpoints that have room to load it, which balances load.
type LoraAffinityFilter struct {
	typedName             plugin.TypedName
	loraAffinityThreshold float64
}

// TypedName returns the type and name tuple of this plugin instance.
func (f *LoraAffinityFilter) TypedName() plugin.TypedName { return f.typedName }

// WithName sets the name of the filter.
func (f *LoraAffinityFilter) WithName(name string) *LoraAffinityFilter {
	f.typedName.Name = name
	return f
}

// Filter groups the endpoints into those with the target adapter active or waiting and those with room for another adapter, and returns
// one group (lora_affinity_filter.go lines 86-121 of the removed code). The draw between two non-empty groups is the hosting runtime's
// "lora-affinity-filter" stream where the router is hosted; the removed code seeded a source from the wall clock.
func (f *LoraAffinityFilter) Filter(ctx context.Context, request *scheduling.InferenceRequest, endpoints []scheduling.Endpoint) []scheduling.Endpoint {
	affinity := make([]scheduling.Endpoint, 0, len(endpoints))
	available := make([]scheduling.Endpoint, 0, len(endpoints))
	for _, e := range endpoints {
		m := e.GetMetrics()
		_, active := m.ActiveModels[request.TargetModel]
		_, waiting := m.WaitingModels[request.TargetModel]
		if active || waiting {
			affinity = append(affinity, e)
		} else if len(m.ActiveModels)+len(m.WaitingModels) < m.MaxActiveModels {
			available = append(available, e)
		}
	}
	if len(affinity) > 0 && len(available) > 0 {
		if hosting.From(ctx).Rand(LoraAffinityFilterType).Float64() < f.loraAffinityThreshold {
			return affinity
		}
		return available
	}
	if len(affinity) > 0 {
		return affinity
	}
	return available
}
