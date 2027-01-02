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

package embed

import (
	"slices"
	"strings"
	"testing"

	contract "github.com/llm-d/llm-d-router/blisembed"
	fwkplugin "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	attrprefix "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/attribute/prefix"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/dataproducer/approximateprefix"
)

// The approximate prefix index's facts are the plugin's own: its defaults (autoTune on over every
// capacity tier, 31250 entries, 64-token blocks), an explicit capacity and block size, the 64-token
// floor, the deprecated blockSize spelling, and capacityTiers naming one tier.
func TestApproxIndexFactsApplyThePluginsDefaults(t *testing.T) {
	for name, tc := range map[string]struct {
		params map[string]any
		want   contract.ApproxPrefixIndex
	}{
		"defaults": {nil, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
		"explicit": {map[string]any{"autoTune": false, "lruCapacityPerServer": float64(1000), "blockSizeTokens": float64(128)},
			contract.ApproxPrefixIndex{Name: "p", EntriesPerEndpoint: 1000, BlockTokens: 128, MinBlockTokens: 64}},
		"floored":    {map[string]any{"blockSizeTokens": float64(16)}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
		"deprecated": {map[string]any{"blockSize": float64(256)}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 256, MinBlockTokens: 64}},
		"hbm only":   {map[string]any{"capacityTiers": []any{"hbm"}}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, FollowsHBM: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
		"cpu only":   {map[string]any{"capacityTiers": []any{"cpu"}}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
	} {
		if got := approxIndexFacts("p", tc.params); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// The approximate indexes Requirements reports are the approximate producers the assembled router
// holds, for the built-in configuration and every reference configuration, the one the loader adds
// itself included: implicitApproxIndex follows the loader's rule from the document, and this keeps
// it from drifting.
func TestReportedApproxIndexesAreTheOnesTheRouterHolds(t *testing.T) {
	type build struct {
		name string
		cfg  string
		e    env
	}
	builds := []build{{"built-in default", "", env{}}}
	for _, pol := range readPolicies(t) {
		for _, f := range []struct {
			p  *string
			pd bool
		}{{pol.Files.Colocated, false}, {pol.Files.PD, true}} {
			if f.p != nil {
				builds = append(builds, build{*f.p, refConfig(t, *f.p), env{pd: f.pd, spec: pol.Requires}})
			}
		}
	}
	for _, b := range builds {
		t.Run(b.name, func(t *testing.T) { checkReportedApproxIndexes(t, b.cfg, b.e) })
	}
}

// Each path by which the loader adds its index, and each that leaves it out, built and compared
// as the reference configurations are.
func TestTheImplicitApproxIndexFollowsTheLoader(t *testing.T) {
	for name, tc := range map[string]struct {
		cfg      string
		implicit bool
	}{
		"no-hit-lru-scorer naming no producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: no-hit-lru-scorer
`, true},
		"a scorer naming its own approximate producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: approx-prefix-cache-producer
  name: mine
- type: prefix-cache-scorer
  parameters:
    prefixMatchInfoProducerName: mine
`, false},
		"a precise producer bearing the default name": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: token-producer
  parameters:
    modelName: m
    vllm: {}
- type: precise-prefix-cache-producer
  name: approx-prefix-cache-producer
- type: prefix-cache-scorer
`, false},
		"prefix-cache-affinity-filter naming no producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: prefix-cache-affinity-filter
`, true},
		"prefix-cache-aware-admitter naming no producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: concurrency-detector
- type: prefix-cache-aware-admitter
  parameters: {saturationDetectorRef: concurrency-detector, shedThreshold: 0.8, minHitRatio: 0.5}
`, true},
		"prefix-cache-aware-admitter naming its own producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: concurrency-detector
- type: approx-prefix-cache-producer
  name: mine
- type: prefix-cache-aware-admitter
  parameters: {saturationDetectorRef: concurrency-detector, shedThreshold: 0.8, minHitRatio: 0.5, prefixMatchInfoProducerName: mine}
`, false},
		"disagg-profile-handler whose decider reads no prefix match info": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: always-disagg-pd-decider
  name: d
- type: disagg-profile-handler
  parameters:
    deciders:
      prefill: d
`, true},
		"p2p-source-producer naming no producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: p2p-source-producer
`, true},
		"disagg-profile-handler with no decider": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: disagg-profile-handler
`, true},
		"disagg-profile-handler whose decider names its producer": {`apiVersion: llm-d.ai/v1
kind: EndpointPickerConfig
plugins:
- type: approx-prefix-cache-producer
  name: mine
- type: prefix-based-pd-decider
  name: d
  parameters:
    nonCachedTokens: 16
    prefixMatchInfoProducerName: mine
- type: disagg-profile-handler
  parameters:
    deciders:
      prefill: d
`, false},
	} {
		t.Run(name, func(t *testing.T) {
			ixs := requirements(&parsedFlags{}, readConfig([]byte(tc.cfg))).ApproxPrefixIndexes
			if got := slices.ContainsFunc(ixs, func(ix contract.ApproxPrefixIndex) bool { return ix.Implicit }); got != tc.implicit {
				t.Errorf("implicit index reported = %v, want %v", got, tc.implicit)
			}
			// p2p-source-producer and prefix-cache-aware-admitter are Alpha.
			e := env{pd: strings.Contains(tc.cfg, "disagg-profile-handler"), spec: poolSpec{Flags: []string{"--allow-experimental-plugins"}}}
			checkReportedApproxIndexes(t, tc.cfg, e)
		})
	}
}

// checkReportedApproxIndexes builds cfg and compares the approximate indexes Requirements reports
// with the approximate producers the assembled router holds.
func checkReportedApproxIndexes(t *testing.T, cfg string, e env) {
	t.Helper()
	p := newKnobPool(t, cfg, e)
	var held []string
	reported := make([]string, 0, len(p.r.Requirements().ApproxPrefixIndexes))
	for _, pl := range p.r.(*Router).emb.Handle.GetAllPlugins() {
		if pl.TypedName().Type == approximateprefix.ApproxPrefixCachePluginType {
			held = append(held, pl.TypedName().Name)
		}
	}
	for _, ix := range p.r.Requirements().ApproxPrefixIndexes {
		reported = append(reported, ix.Name)
		if ix.Implicit != (cfg == "" || !declares(readConfig([]byte(cfg)).plugins, ix.Name)) {
			t.Errorf("index %q: Implicit = %v", ix.Name, ix.Implicit)
		}
	}
	slices.Sort(held)
	slices.Sort(reported)
	if !slices.Equal(held, reported) {
		t.Errorf("the router holds approximate indexes %q, Requirements reports %q", held, reported)
	}
}

func declares(plugins []pluginSpec, name string) bool {
	return slices.ContainsFunc(plugins, func(p pluginSpec) bool { return p.name() == name })
}

// prefixProducerOf knows every plugin type the hosting runs that requires prefix match info: each
// audited type, built with its defaults, requires the default producer's match info exactly when
// prefixProducerOf says so. Factories requiring parameters are skipped and logged.
func TestPrefixProducerOfCoversTheAuditedTypes(t *testing.T) {
	p := newKnobPool(t, "", env{})
	handle := p.r.(*Router).emb.Handle
	key := attrprefix.PrefixCacheMatchInfoDataKey.String()
	var skipped []string
	for typ := range audited {
		factory, ok := fwkplugin.Registry[typ]
		if !ok { // a TypedName type audited beside its registered type
			continue
		}
		built, err := factory("probe-"+typ, nil, handle)
		if err != nil {
			skipped = append(skipped, typ)
			continue
		}
		requires := false
		if c, ok := built.(fwkplugin.ConsumerPlugin); ok {
			for k := range c.Consumes().Required {
				requires = requires || k.String() == key
			}
		}
		producer, says := prefixProducerOf(pluginSpec{Type: typ}, nil)
		if says = says && producer == defaultPrefixProducer; says != requires {
			t.Errorf("%s: requires the default producer's match info = %v, prefixProducerOf says %v", typ, requires, says)
		}
	}
	slices.Sort(skipped)
	t.Logf("not built with defaults: %q", skipped)
}
