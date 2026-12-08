/*
Copyright 2026 The Kubernetes Authors.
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

package runner

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	configapiv1 "github.com/llm-d/llm-d-router/apix/config/v1"
	"github.com/llm-d/llm-d-router/pkg/epp/datastore"
	fwkplugin "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/cross_plugin/redis"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/discovery/k8speer"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requestcontrol/requestattributereporter"
	"github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/parsers/vertexai"
	runserver "github.com/llm-d/llm-d-router/pkg/epp/server"
	"github.com/llm-d/llm-d-router/pkg/epp/startup"
)

// Package startup holds the copy of this package's startup steps that a router hosted in a
// simulator runs. These tests keep the copy equal to the original.

// serverOnly are the plugin types startup registers as placeholders, because their packages
// link a Kubernetes client, the Vertex AI protobufs, a Redis client or CEL. Each constant in
// startup must be the type the real package registers.
func TestStartupServerOnlyTypesMatchTheirPackages(t *testing.T) {
	for want, got := range map[string]string{
		k8speer.PluginType:                                    startup.K8sPeerDiscoveryType,
		vertexai.VertexAIParserType:                           startup.VertexAIParserType,
		redis.RedisSyncerType:                                 startup.RedisSyncerType,
		requestattributereporter.RequestAttributeReporterType: startup.RequestAttributeReporterType,
	} {
		require.Equal(t, want, got)
	}
}

type registrySnapshot struct {
	types       []string
	stability   map[string]fwkplugin.StabilityLevel
	deprecated  map[string]bool
	defaultProd map[string]string
	pluginDeps  []string
}

// snapshot registers with register on empty registries and returns what they hold, restoring the
// process-wide registries afterwards.
func snapshot(t *testing.T, register func()) registrySnapshot {
	t.Helper()
	savedReg, savedMeta := maps.Clone(fwkplugin.Registry), maps.Clone(fwkplugin.RegistryMetadata)
	savedProd, savedDeps := maps.Clone(fwkplugin.DefaultProducerRegistry), maps.Clone(fwkplugin.PluginsWithPluginDependencies)
	t.Cleanup(func() {
		clear(fwkplugin.Registry)
		maps.Copy(fwkplugin.Registry, savedReg)
		clear(fwkplugin.RegistryMetadata)
		maps.Copy(fwkplugin.RegistryMetadata, savedMeta)
		clear(fwkplugin.DefaultProducerRegistry)
		maps.Copy(fwkplugin.DefaultProducerRegistry, savedProd)
		clear(fwkplugin.PluginsWithPluginDependencies)
		maps.Copy(fwkplugin.PluginsWithPluginDependencies, savedDeps)
	})
	clear(fwkplugin.Registry)
	clear(fwkplugin.RegistryMetadata)
	clear(fwkplugin.DefaultProducerRegistry)
	clear(fwkplugin.PluginsWithPluginDependencies)
	register()
	s := registrySnapshot{stability: map[string]fwkplugin.StabilityLevel{}, deprecated: map[string]bool{}, defaultProd: maps.Clone(fwkplugin.DefaultProducerRegistry)}
	for typ := range fwkplugin.Registry {
		s.types = append(s.types, typ)
		s.stability[typ] = fwkplugin.RegistryMetadata[typ].Stability
		s.deprecated[typ] = fwkplugin.RegistryMetadata[typ].Deprecated
	}
	for typ := range fwkplugin.PluginsWithPluginDependencies {
		s.pluginDeps = append(s.pluginDeps, typ)
	}
	slices.Sort(s.types)
	slices.Sort(s.pluginDeps)
	return s
}

// TestStartupRegistersTheRunnersPlugins: the hosted router knows exactly the plugin types the
// deployed router knows, with the same stability, deprecation, default producers and plugin
// dependencies. A release that adds a plugin to this package's registration fails here until
// package startup registers it.
func TestStartupRegistersTheRunnersPlugins(t *testing.T) {
	deployed := snapshot(t, NewRunner().registerInTreePlugins)
	hosted := snapshot(t, startup.NewCore().RegisterInTreePlugins)
	require.NotEmpty(t, deployed.types)
	require.Equal(t, deployed, hosted)
}

// TestStartupLoadsWhatTheRunnerLoads: every reference configuration, and the router's built-in
// default, loads on the deployed router's startup path and on the hosted one to the same
// plugins, profiles and data layer, or is refused by both. The configurations naming a plugin
// type that only the deployed router has are refused on the hosted path, by that type's name.
func TestStartupLoadsWhatTheRunnerLoads(t *testing.T) {
	serverOnly := []string{startup.K8sPeerDiscoveryType, startup.VertexAIParserType, startup.RedisSyncerType, startup.RequestAttributeReporterType}
	texts := map[string]string{"built-in default": ""}
	idx := readIndex(t)
	experimental := map[string]bool{"built-in default": false}
	for _, p := range idx.Policies {
		for shape, name := range files(p.Files) {
			key := p.Name + "/" + shape
			texts[key] = readRef(t, name)
			experimental[key] = slices.Contains(p.Requires.EPPFlags, "--allow-experimental-plugins")
		}
	}
	compared := 0
	for name, text := range texts {
		t.Run(name, func(t *testing.T) {
			r, cfg, err := loadWith(t, text, experimental[name])
			require.NoError(t, err)
			want := effective(t, r, cfg)

			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			opts := runserver.NewOptions()
			opts.ConfigText = text
			opts.PoolName = "reference-config-pool"
			opts.AllowExperimentalPlugins = experimental[name]
			c := startup.NewCore()
			raw, err := c.ParseConfigurationPhaseOne(ctx, opts)
			if err != nil {
				t.Fatalf("hosted phase one: %v", err)
			}
			ds := datastore.NewDatastore(ctx, c.SetupMetricsCollection(opts))
			_, err = c.ParseConfigurationPhaseTwo(ctx, raw, ds, opts.RefreshMetricsInterval)
			named := ""
			for _, typ := range serverOnly {
				if slices.ContainsFunc(raw.Plugins, func(p configapiv1.PluginSpec) bool { return p.Type == typ }) {
					named = typ
				}
			}
			if named != "" {
				require.Error(t, err, "the hosted router instantiated %s", named)
				require.Contains(t, err.Error(), named)
				return
			}
			require.NoError(t, err)
			compared++
			got := hostedEffective(t, c, raw)
			require.Equal(t, want, got)
		})
	}
	require.Greater(t, compared, 5, "the comparison ran on too few configurations to mean anything")
}

// hostedEffective is effective for the hosted startup path.
func hostedEffective(t *testing.T, c *startup.Core, cfg *configapiv1.EndpointPickerConfig) string {
	t.Helper()
	all := c.PluginHandle.GetAllPluginsWithNames()
	plugins := make([]string, 0, len(all))
	for name, p := range all {
		plugins = append(plugins, name+":"+p.TypedName().Type)
	}
	slices.Sort(plugins)
	profiles, err := json.Marshal(cfg.SchedulingProfiles)
	require.NoError(t, err)
	data, err := json.Marshal(cfg.DataLayer)
	require.NoError(t, err)
	return strings.Join(plugins, ",") + "\n" + string(profiles) + "\n" + string(data)
}
