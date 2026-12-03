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
	"errors"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/log"

	logutil "github.com/llm-d/llm-d-router/pkg/common/observability/logging"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
)

// DecisionTreeFilterType is the registered name of the decision-tree filter.
const DecisionTreeFilterType = "decision-tree-filter"

var _ scheduling.Filter = &DecisionTreeFilter{}

// DecisionTreeFilter applies a current filter and then recursively applies the next filter chosen by whether the current filter left any
// endpoint. It builds a flow chart of filters. Ported from decision_tree_filter.go lines 45-176 of the removed code; a tree takes the type and
// name of its current filter, as there.
type DecisionTreeFilter struct {
	Current scheduling.Filter
	// NextOnSuccess is applied to the filtered result when Current leaves at least one endpoint.
	NextOnSuccess scheduling.Filter
	// NextOnFailure is applied to the original input when Current leaves none.
	NextOnFailure scheduling.Filter
	// NextOnSuccessOrFailure serves both cases when the specific one is nil.
	NextOnSuccessOrFailure scheduling.Filter
}

type decisionTreeFilterParameters struct {
	Current                *decisionTreeFilterEntry `json:"current"`
	NextOnSuccess          *decisionTreeFilterEntry `json:"nextOnSuccess"`
	NextOnFailure          *decisionTreeFilterEntry `json:"nextOnFailure"`
	NextOnSuccessOrFailure *decisionTreeFilterEntry `json:"nextOnSuccessOrFailure"`
}

type decisionTreeFilterEntry struct {
	PluginRef    *string                       `json:"pluginRef" pluginRef:""`
	DecisionTree *decisionTreeFilterParameters `json:"decisionTree"`
}

// DecisionTreeConfigParser returns the parsed parameters so that the configuration loader can read the plugins the tree refers to
// (their pluginRef fields) and instantiate them first; the removed code relied on the file order alone.
func DecisionTreeConfigParser(rawParameters *json.Decoder, _ plugin.Handle) (any, error) {
	parameters := decisionTreeFilterParameters{}
	if rawParameters == nil {
		return nil, errors.New("the decision-tree filter needs parameters")
	}
	if err := rawParameters.Decode(&parameters); err != nil {
		return nil, fmt.Errorf("failed to parse the parameters of the '%s' filter - %w", DecisionTreeFilterType, err)
	}
	return &parameters, nil
}

// DecisionTreeFilterFactory defines the factory function for DecisionTreeFilter.
func DecisionTreeFilterFactory(name string, rawParameters *json.Decoder, handle plugin.Handle) (plugin.Plugin, error) {
	parameters := decisionTreeFilterParameters{}
	if rawParameters == nil {
		return nil, fmt.Errorf("the '%s' filter needs parameters", name)
	}
	if err := rawParameters.Decode(&parameters); err != nil {
		return nil, fmt.Errorf("failed to parse the parameters of the '%s' filter - %w", name, err)
	}
	return loadDecisionTree(&parameters, handle)
}

func loadDecisionTree(parameters *decisionTreeFilterParameters, handle plugin.Handle) (*DecisionTreeFilter, error) {
	result := &DecisionTreeFilter{}
	var err error
	if parameters.Current == nil {
		return nil, errors.New("a current filter must be specified")
	}
	if result.Current, err = loadDecisionTreeEntry(parameters.Current, handle); err != nil {
		return nil, err
	}
	for _, next := range []struct {
		entry *decisionTreeFilterEntry
		dst   *scheduling.Filter
	}{
		{parameters.NextOnSuccess, &result.NextOnSuccess},
		{parameters.NextOnFailure, &result.NextOnFailure},
		{parameters.NextOnSuccessOrFailure, &result.NextOnSuccessOrFailure},
	} {
		if next.entry == nil {
			continue
		}
		if *next.dst, err = loadDecisionTreeEntry(next.entry, handle); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func loadDecisionTreeEntry(entry *decisionTreeFilterEntry, handle plugin.Handle) (scheduling.Filter, error) {
	if entry.PluginRef != nil && entry.DecisionTree != nil {
		return nil, errors.New("both pluginRef and decisionTree may not be specified")
	}
	if entry.PluginRef != nil {
		instance := handle.Plugin(*entry.PluginRef)
		if instance == nil {
			return nil, errors.New(*entry.PluginRef + " is a reference to an undefined Plugin")
		}
		if f, ok := instance.(scheduling.Filter); ok {
			return f, nil
		}
		return nil, errors.New(*entry.PluginRef + " is not a filter")
	} else if entry.DecisionTree != nil {
		return loadDecisionTree(entry.DecisionTree, handle)
	}
	return nil, errors.New("either pluginRef or decisionTree must be specified")
}

// TypedName is the current filter's.
func (f *DecisionTreeFilter) TypedName() plugin.TypedName {
	if f == nil {
		return plugin.TypedName{Type: "nil", Name: ""}
	}
	return f.Current.TypedName()
}

// Filter applies Current, then the next filter its outcome selects.
func (f *DecisionTreeFilter) Filter(ctx context.Context, request *scheduling.InferenceRequest, endpoints []scheduling.Endpoint) []scheduling.Endpoint {
	loggerTrace := log.FromContext(ctx).V(logutil.TRACE)
	filtered := f.Current.Filter(ctx, request, endpoints)

	next := f.NextOnSuccessOrFailure
	if len(filtered) > 0 {
		if f.NextOnSuccess == nil && f.NextOnSuccessOrFailure == nil {
			return filtered
		}
		if f.NextOnSuccess != nil {
			next = f.NextOnSuccess
		}
		loggerTrace.Info("Filter succeeded", "filter", f.TypedName(), "next", next.TypedName(), "filteredEndpointCount", len(filtered))
		// On success the next filter sees the filtered result.
		return next.Filter(ctx, request, filtered)
	}
	if f.NextOnFailure == nil && f.NextOnSuccessOrFailure == nil {
		return filtered
	}
	if f.NextOnFailure != nil {
		next = f.NextOnFailure
	}
	loggerTrace.Info("Filter failed", "filter", f.TypedName(), "next", next.TypedName())
	// On failure the next filter sees the original input.
	return next.Filter(ctx, request, endpoints)
}
