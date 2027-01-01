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
	"cmp"

	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/admitter/prefixcacheaware"
	approxprefixconstants "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/dataproducer/approximateprefix/constants"
	p2psourceconstants "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/dataproducer/p2psource/constants"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/filter/prefixcacheaffinity"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/profilehandler/disagg"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/scorer/nohitlru"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/scorer/prefix"
)

// defaultPrefixProducer is the default producer of prefix match info: the name a plugin's required
// data key carries when the plugin names no producer, and the plugin the router's loader adds, with
// its defaults, when no plugin bears that name (runner.go registers it as the default producer;
// datalayer.CreateMissingDataProducers creates it).
const defaultPrefixProducer = approxprefixconstants.ApproxPrefixCachePluginType

// builtinPlugins are the plugins of the router's built-in configuration (loader.loadDefaultConfig,
// used when no configuration is given) that bear on an implicit approximate index.
var builtinPlugins = []pluginSpec{{Type: prefix.PrefixCacheScorerPluginType}}

// implicitApproxIndex reports whether the router's loader adds an approximate prefix index of its
// own to a configuration with plugins: a plugin requires prefix match info from the default
// producer and no plugin bears its name. Which key a plugin requires follows its Consumes, for the
// plugin types the hosting runs (audited); TestPrefixProducerOfCoversTheAuditedTypes checks that
// list against the plugins themselves. Types the hosting refuses are left out, since a
// configuration naming one does not build. Among them are two more paths of the loader's to the
// index: selective-kv-policy, which requires the key when it loads by threshold, and the
// predicted-latency-producer the loader adds for latency consumers, which requires the default
// producer's key itself.
func implicitApproxIndex(plugins []pluginSpec) bool {
	named := map[string]pluginSpec{}
	for _, p := range plugins {
		named[p.name()] = p
	}
	if _, present := named[defaultPrefixProducer]; present {
		return false
	}
	for _, p := range plugins {
		if producer, ok := prefixProducerOf(p, named); ok && producer == defaultPrefixProducer {
			return true
		}
	}
	return false
}

// prefixProducerOf is the producer of the prefix match info p requires, if p requires any.
func prefixProducerOf(p pluginSpec, named map[string]pluginSpec) (string, bool) {
	own := func(q pluginSpec) string {
		name, _ := q.Parameters["prefixMatchInfoProducerName"].(string)
		return cmp.Or(name, defaultPrefixProducer)
	}
	switch p.Type {
	case prefix.PrefixCacheScorerPluginType, nohitlru.NoHitLRUType, prefixcacheaffinity.PluginType,
		disagg.PrefixBasedPDDeciderPluginType, p2psourceconstants.P2PSourcePluginType, prefixcacheaware.PluginType:
		return own(p), true
	case disagg.DisaggProfileHandlerType:
		// The handler requires its prefill decider's key when the decider reads prefix match info,
		// and the default producer's otherwise.
		deciders, _ := p.Parameters["deciders"].(map[string]any)
		name, _ := deciders["prefill"].(string)
		if d, ok := named[name]; ok && d.Type == disagg.PrefixBasedPDDeciderPluginType {
			return own(d), true
		}
		return defaultPrefixProducer, true
	}
	return "", false
}
