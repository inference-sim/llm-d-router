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

	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
)

const (
	// LowQueueFilterType is the registered name of the low-queue filter.
	LowQueueFilterType = "low-queue-filter"
	// DefaultQueueingThresholdLoRA is the threshold used when the configuration states none.
	DefaultQueueingThresholdLoRA = 128
)

type lowQueueFilterParameters struct {
	Threshold int `json:"threshold"`
}

var _ scheduling.Filter = &LowQueueFilter{}

// LowQueueFilterFactory defines the factory function for LowQueueFilter.
// Ported from kubernetes-sigs/gateway-api-inference-extension, as carried in this repository's history at commit ea23709b^ (the parent of
// "Deprecate legacy filters", ea23709b), pkg/epp/scheduling/framework/plugins/filter/low_queue_filter.go lines 34-89. The decision rule is unchanged; the plugin
// interfaces are this repository's current ones.
func LowQueueFilterFactory(name string, rawParameters *json.Decoder, _ plugin.Handle) (plugin.Plugin, error) {
	parameters := lowQueueFilterParameters{Threshold: DefaultQueueingThresholdLoRA}
	if rawParameters != nil {
		if err := rawParameters.Decode(&parameters); err != nil {
			return nil, fmt.Errorf("failed to parse the parameters of the '%s' filter - %w", LowQueueFilterType, err)
		}
	}
	return NewLowQueueFilter(parameters.Threshold).WithName(name), nil
}

// NewLowQueueFilter initializes a new LowQueueFilter and returns its pointer.
func NewLowQueueFilter(threshold int) *LowQueueFilter {
	return &LowQueueFilter{
		typedName:             plugin.TypedName{Type: LowQueueFilterType, Name: LowQueueFilterType},
		queueingThresholdLoRA: threshold,
	}
}

// LowQueueFilter returns endpoints whose waiting queue size is at most a configured threshold.
type LowQueueFilter struct {
	typedName             plugin.TypedName
	queueingThresholdLoRA int
}

// TypedName returns the type and name tuple of this plugin instance.
func (f *LowQueueFilter) TypedName() plugin.TypedName { return f.typedName }

// WithName sets the name of the filter.
func (f *LowQueueFilter) WithName(name string) *LowQueueFilter {
	f.typedName.Name = name
	return f
}

// Filter keeps the endpoints whose waiting queue is at most the threshold (low_queue_filter.go lines 79-89 of the removed code).
func (f *LowQueueFilter) Filter(_ context.Context, _ *scheduling.InferenceRequest, endpoints []scheduling.Endpoint) []scheduling.Endpoint {
	filtered := []scheduling.Endpoint{}
	for _, e := range endpoints {
		if e.GetMetrics().WaitingQueueSize <= f.queueingThresholdLoRA {
			filtered = append(filtered, e)
		}
	}
	return filtered
}
