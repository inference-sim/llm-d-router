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
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	contract "github.com/llm-d/llm-d-router/blisembed"
	"github.com/llm-d/llm-d-router/blisembed/embedtest"

	fwkplugin "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	sessionidconstants "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/requesthandling/dataproducer/sessionid/constants"
	filtersessionaffinity "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/filter/sessionaffinity"
	scoresessionaffinity "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/scorer/sessionaffinity"
)

// defaultFlags select a standalone pool of every pod labeled for serving.
var defaultFlags = []string{"--endpoint-selector=llm-d.ai/inference-serving=true", "--endpoint-target-ports=8000"}

func build(t *testing.T, cfg contract.Config) (contract.Router, error) {
	t.Helper()
	r, err := New(context.Background(), embedtest.NewRuntime(1), cfg)
	if err == nil {
		t.Cleanup(r.Stop)
	}
	return r, err
}

// configHeader is an EndpointPickerConfig's type.
const configHeader = "apiVersion: llm-d.ai/v1\nkind: EndpointPickerConfig\n"

// withConfig is a standalone pool with the configuration epc (its type header added).
func withConfig(epc string) contract.Config {
	if epc != "" && !strings.HasPrefix(epc, "apiVersion") && epc != "[:" {
		epc = configHeader + epc
	}
	return contract.Config{Flags: defaultFlags, Config: []byte(epc)}
}

// TestUnsupportedPluginIsRefusedBeforeItsConstructorRuns: a plugin type the fork has not audited
// is refused at its factory, so its real constructor (which may start goroutines, timers or
// external work) never runs, with an error that wraps a RefusalError naming it (F6).
func TestUnsupportedPluginIsRefusedBeforeItsConstructorRuns(t *testing.T) {
	const typ = "embed-test-constructor-recorder"
	ran := false
	fwkplugin.Register(typ, fwkplugin.StabilityStable, func(string, *json.Decoder, fwkplugin.Handle) (fwkplugin.Plugin, error) {
		ran = true
		return nil, errors.New("the real constructor ran")
	})
	t.Cleanup(func() { delete(fwkplugin.Registry, typ); delete(fwkplugin.RegistryMetadata, typ) })
	cfg := withConfig("plugins:\n- type: " + typ + "\n- type: queue-scorer\n- type: max-score-picker\n- type: single-profile-handler\n" +
		"schedulingProfiles:\n- name: default\n  plugins:\n  - pluginRef: queue-scorer\n  - pluginRef: max-score-picker\n")
	_, err := build(t, cfg)
	var re *contract.RefusalError
	if !errors.As(err, &re) || re.Type != typ || re.Reason != notAudited {
		t.Fatalf("want %s refused as not audited, got %v", typ, err)
	}
	if !strings.HasPrefix(err.Error(), "llm-d router: ") || !strings.Contains(err.Error(), refusedPrefix+`plugin "`+typ+`" (type `+typ+`): `+notAudited) {
		t.Errorf("refusal text %q", err)
	}
	if ran {
		t.Fatal("the unsupported plugin's constructor ran before the refusal")
	}
	cfg.Allow = func(string) (bool, string) { return true, "" }
	if _, err := build(t, cfg); !errors.As(err, &re) || re.Reason != notAudited {
		t.Fatalf("an unaudited type the host allows must still be refused as not audited, got %v", err)
	}
}

// TestRefusalPrecedence: a type the fork cannot host is refused with its own reason before the
// host is asked; a type the host refuses is refused with the host's reason; an audited type the
// host allows runs.
func TestRefusalPrecedence(t *testing.T) {
	asked := map[string]bool{}
	p := policy{allow: func(typ string) (bool, string) {
		asked[typ] = true
		if typ == "queue-scorer" || typ == "session-affinity-scorer" {
			return false, "host says no"
		}
		return true, ""
	}}
	for _, tc := range []struct{ typ, reason string }{
		{"redis-syncer", "it synchronizes through an external Redis"},
		{"queue-scorer", "host says no"},
		{"session-affinity-scorer", "host says no"},
		{"mm-embeddings-cache-producer", notAudited},
		{"max-score-picker", ""},
	} {
		reason, ok := p.refusal(tc.typ)
		if reason != tc.reason || ok != (tc.reason == "") {
			t.Errorf("refusal(%s) = %q, %v; want %q", tc.typ, reason, ok, tc.reason)
		}
	}
	if asked["redis-syncer"] {
		t.Error("the host was asked about a type the fork cannot host")
	}
	for typ := range hostingReasons {
		if audited[typ] {
			t.Errorf("%s is both audited and refused by the fork", typ)
		}
	}
}

// TestSessionAffinityTypesAreHostedWhenTheHostAllowsThem: the three session-affinity types are
// audited, so when the host allows them the fork's refusal check passes them (no refusal reason);
// a type that is neither audited nor refused by the fork is refused as not audited
// (inference-sim/blis-substrate#338). The test checks the refusal decision only; it does not
// build a router that runs the plugins.
func TestSessionAffinityTypesAreHostedWhenTheHostAllowsThem(t *testing.T) {
	p := policy{allow: func(string) (bool, string) { return true, "" }}
	for _, typ := range []string{
		scoresessionaffinity.SessionAffinityType,
		filtersessionaffinity.SessionAffinityType,
		sessionidconstants.SessionIDProducerType,
	} {
		if reason, ok := p.refusal(typ); !ok || reason != "" {
			t.Errorf("refusal(%s) = %q, %v; want the type hosted", typ, reason, ok)
		}
	}
}

// TestUnsupportedPluginReachedThroughFlowControlIsRefused: a plugin the configuration reaches only
// through a flow-control reference (llm-d's test/e2e/artifacts/config/sim-program-aware-config.yaml) is
// refused at startup, never run unconverted.
func TestUnsupportedPluginReachedThroughFlowControlIsRefused(t *testing.T) {
	config := "plugins:\n- type: program-aware-fairness\n- type: queue-scorer\n- type: max-score-picker\n- type: single-profile-handler\n" +
		"featureGates:\n- flowControl\nflowControl:\n  defaultPriorityBand:\n    fairnessPolicyRef: program-aware-fairness\n" +
		"schedulingProfiles:\n- name: default\n  plugins:\n  - pluginRef: queue-scorer\n  - pluginRef: max-score-picker\n"
	_, err := build(t, withConfig(config))
	var re *contract.RefusalError
	if !errors.As(err, &re) || re.Type != "program-aware-fairness" {
		t.Fatalf("want program-aware-fairness refused, got %v", err)
	}
	ref := strings.Replace(config, "- type: program-aware-fairness\n", "", 1) // reached through the ref alone
	if _, err := build(t, withConfig(ref)); err == nil || !strings.Contains(err.Error(), "program-aware-fairness") {
		t.Fatalf("want program-aware-fairness refused when only the flow-control ref names it, got %v", err)
	}
}

// TestFactoriesRestored: a refusal policy does not outlive the construction it guarded.
func TestFactoriesRestored(t *testing.T) {
	cfg := withConfig("")
	cfg.Allow = func(typ string) (bool, string) { return typ != "queue-scorer", "no" }
	if _, err := build(t, cfg); err == nil {
		t.Fatal("the default configuration has a queue-scorer; want it refused")
	}
	if _, err := build(t, withConfig("")); err != nil {
		t.Fatalf("a later router without a policy must construct: %v", err)
	}
}

// TestNewRefusals: each refusal New makes itself, with its text, in the order New documents.
func TestNewRefusals(t *testing.T) {
	pd := "plugins:\n- type: token-producer\n  parameters:\n    modelName: m\n    vllm:\n      endpointDiscovery:\n        discoverModelLimits: true\n"
	precise := func(index string) string {
		return "plugins:\n- type: precise-prefix-cache-producer\n  parameters:\n    indexerConfig:\n      kvBlockIndexConfig:\n        " + index + "\n"
	}
	for _, tc := range []struct {
		name string
		cfg  contract.Config
		want string
	}{
		{"bad flag", contract.Config{Flags: []string{"--no-such-flag"}}, "EPP flags: unknown flag: --no-such-flag"},
		{"stray argument", contract.Config{Flags: append([]string{"stray"}, defaultFlags...)}, `EPP flags: unexpected arguments ["stray"]`},
		{"config file", contract.Config{Flags: append([]string{"--config-file=/nonexistent/x.yaml"}, defaultFlags...)}, "EPP flag --config-file: open /nonexistent/x.yaml: no such file or directory"},
		{"no pool", contract.Config{Flags: []string{"--pool-name=nope"}}, "--pool-name=nope: no InferencePool default/nope in the manifests"},
		{"pool with selector", contract.Config{Flags: defaultFlags, Manifests: []byte(testPool)},
			"the manifests define an InferencePool but the EPP flags select a standalone pool (--endpoint-selector); pass --pool-name"},
		{"pod manifest", contract.Config{Flags: defaultFlags, Manifests: []byte("apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n")},
			"manifest document 0: a Pod manifest cannot be simulated: BLIS creates the model-server pods from the scenario"},
		{"endpoint discovery", withConfig(pd), refusedPrefix + `plugin "token-producer" probes model limits (vllm.endpointDiscovery.discoverModelLimits)`},
		{"redis index", withConfig(precise("redisConfig:\n          address: x")), refusedPrefix + `plugin "precise-prefix-cache-producer" keeps its index in Redis, an external service`},
		{"cost-aware index", withConfig(precise("costAwareMemoryConfig:\n          size: 1GiB")), refusedPrefix + `plugin "precise-prefix-cache-producer" uses the cost-aware index`},
		{"endpoint discovery, capitalized keys", withConfig("plugins:\n- type: token-producer\n  parameters:\n    modelName: m\n    VLLM:\n      EndpointDiscovery:\n        DiscoverModelLimits: true\n"),
			refusedPrefix + `plugin "token-producer" probes model limits (vllm.endpointDiscovery.discoverModelLimits)`},
		{"redis index, capitalized keys", withConfig("plugins:\n- type: precise-prefix-cache-producer\n  parameters:\n    IndexerConfig:\n      KVBlockIndexConfig:\n        RedisConfig:\n          address: 127.0.0.1:1\n"),
			refusedPrefix + `plugin "precise-prefix-cache-producer" keeps its index in Redis, an external service`},
		{"redis index, empty block", withConfig(precise("redisConfig: {}")), refusedPrefix + `plugin "precise-prefix-cache-producer" keeps its index in Redis, an external service`},
		{"cost-aware index, empty block", withConfig(precise("CostAwareMemoryConfig: {}")), refusedPrefix + `plugin "precise-prefix-cache-producer" uses the cost-aware index`},
		{"kv events concurrency 0, capitalized keys", withConfig("plugins:\n- type: precise-prefix-cache-producer\n  parameters:\n    KVEventsConfig:\n      Concurrency: 0\n"),
			refusedPrefix + `plugin "precise-prefix-cache-producer" sets kvEventsConfig.concurrency 0; the router refuses a value that is not positive`},
		{"affinity filter on the latency predictor, capitalized key", withConfig("plugins:\n- type: prefix-cache-affinity-filter\n  parameters:\n    TTFTSource: latencyPredictor\n"),
			refusedPrefix + `plugin "prefix-cache-affinity-filter" reads TTFT from the latency predictor (ttftSource latencyPredictor), an external service`},
		{"kv events unregistered engine type", withConfig("plugins:\n- type: token-producer\n  parameters:\n    modelName: m\n    vllm:\n      url: http://render.embedtest.local:8000\n" +
			"- type: precise-prefix-cache-producer\n  parameters:\n    kvEventsConfig:\n      engineType: trtllm\n"),
			"llm-d router: failed to parse configuration: failed to load the configuration - plugin instantiation failed: failed to create plugin 'precise-prefix-cache-producer' " +
				`(type: precise-prefix-cache-producer): failed to create precise-prefix-cache-producer plugin: failed to create KV-events engine adapter: unsupported engine type: "trtllm"`},
		{"kv events concurrency 0", withConfig("plugins:\n- type: precise-prefix-cache-producer\n  parameters:\n    kvEventsConfig:\n      concurrency: 0\n"),
			refusedPrefix + `plugin "precise-prefix-cache-producer" sets kvEventsConfig.concurrency 0; the router refuses a value that is not positive`},
		{"flow control cross replica", withConfig("flowControl:\n  crossReplica:\n    syncerPluginRef: s\n"),
			refusedPrefix + "flowControl.crossReplica is set; BLIS runs one router replica (LIF-6)"},
		{"data layer cross replica", withConfig("dataLayer:\n  crossReplica:\n    syncerPluginRef: s\n"),
			refusedPrefix + "dataLayer.crossReplica is set; BLIS runs one router replica (LIF-6)"},
		{"affinity filter on the latency predictor", withConfig("plugins:\n- type: prefix-cache-affinity-filter\n  parameters:\n    ttftSource: latencyPredictor\n"),
			refusedPrefix + `plugin "prefix-cache-affinity-filter" reads TTFT from the latency predictor (ttftSource latencyPredictor), an external service`},
		{"peer topology", withConfig("plugins:\n- type: topology-extractor\n- type: topology-affinity-filter\n  parameters:\n    peerTopologyHeader: x\n"),
			refusedPrefix + "topology-affinity-filter peerTopologyHeader requires a coordinator; BLIS embeds one EPP"},
		{"topology without extractor", withConfig("plugins:\n- type: topology-affinity-filter\n"),
			refusedPrefix + `topology-affinity-filter needs topology-extractor "topology-extractor"`},
		{"malformed config", withConfig("[:"), "llm-d router: failed to parse configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := build(t, tc.cfg)
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error starting %q", err, tc.want)
			}
		})
	}
}

// TestCheckRunsFirstAndUnwrapped: the host check sees the Requirements and Pool before any
// hosting refusal or plugin is built, and its error is returned as is.
func TestCheckRunsFirstAndUnwrapped(t *testing.T) {
	hostErr := errors.New("host refuses")
	cfg := withConfig("plugins:\n- type: precise-prefix-cache-producer\n  parameters:\n    tokenProcessorConfig:\n      blockSizeTokens: 64\n" +
		"    indexerConfig:\n      kvBlockIndexConfig:\n        redisConfig:\n          address: x\n")
	var got contract.Requirements
	cfg.Check = func(req contract.Requirements, _ contract.Pool) error { got = req; return hostErr }
	cfg.Allow = func(string) (bool, string) { t.Error("Allow consulted before Check"); return true, "" }
	if _, err := build(t, cfg); err != hostErr { //nolint:errorlint // the contract requires it unwrapped
		t.Fatalf("got %v, want the host's error unwrapped", err)
	}
	if len(got.PrefixIndexes) != 1 || got.PrefixIndexes[0].BlockSize != 64 {
		t.Errorf("Check saw PrefixIndexes %+v", got.PrefixIndexes)
	}
}

// The host can refuse a metric mapping only if Check sees its configured series.
func TestCheckCanRefuseEngineMetricSpecs(t *testing.T) {
	for _, key := range []string{"deferredRequestsSpec", "cacheTotalTokensSpec", "cacheOffloadDetectionSpec"} {
		t.Run(key, func(t *testing.T) {
			cfg := withConfig(`plugins:
- type: core-metrics-extractor
  parameters:
    engineConfigs:
    - name: vllm
      ` + key + ": custom:unpublished\n")
			refused := errors.New("unpublished metric")
			cfg.Check = func(req contract.Requirements, _ contract.Pool) error {
				if len(req.Extractors) != 1 || len(req.Extractors[0].Engines) != 1 {
					t.Fatalf("expected one engine mapping, got %+v", req.Extractors)
				}
				if req.Extractors[0].Engines[0].Series[key] == "custom:unpublished" {
					return refused
				}
				return nil
			}
			if _, err := build(t, cfg); !errors.Is(err, refused) {
				t.Fatalf("expected host refusal for %s, got %v", key, err)
			}
		})
	}
}

// TestRequirements: the facts of each configuration form a host checks, with the router's
// defaults applied.
func TestRequirements(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flags []string
		cfg   string
		want  contract.Requirements
	}{
		{"defaults", nil, "", contract.Requirements{Extractors: []contract.MetricsExtractor{
			{Name: "core-metrics-extractor", Implicit: true, EngineLabelKey: "llm-d.ai/engine-type", DefaultEngine: "vllm"}},
			ApproxPrefixIndexes: []contract.ApproxPrefixIndex{{Name: "approx-prefix-cache-producer", Implicit: true, FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}}}},
		{"inert flags", []string{"--tracing=true", "--ha-enable-leader-election"}, "", contract.Requirements{
			InertFlags:          []string{"--ha-enable-leader-election", "--tracing"},
			Extractors:          []contract.MetricsExtractor{{Name: "core-metrics-extractor", Implicit: true, EngineLabelKey: "llm-d.ai/engine-type", DefaultEngine: "vllm"}},
			ApproxPrefixIndexes: []contract.ApproxPrefixIndex{{Name: "approx-prefix-cache-producer", Implicit: true, FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}}}},
		{"approximate indexes, in configuration order", nil, `plugins:
- type: approx-prefix-cache-producer
  name: b
  parameters:
    autoTune: false
    lruCapacityPerServer: 1000
    blockSizeTokens: 128
- type: approx-prefix-cache-producer
  name: a
  parameters:
    blockSize: 256
- type: prefix-cache-scorer
`, contract.Requirements{
			Extractors: []contract.MetricsExtractor{{Name: "core-metrics-extractor", Implicit: true, EngineLabelKey: "llm-d.ai/engine-type", DefaultEngine: "vllm"}},
			ApproxPrefixIndexes: []contract.ApproxPrefixIndex{
				{Name: "b", EntriesPerEndpoint: 1000, BlockTokens: 128, MinBlockTokens: 64},
				{Name: "a", FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 256, MinBlockTokens: 64},
				{Name: "approx-prefix-cache-producer", Implicit: true, FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64},
			},
		}},
		{"extractor, source, index, topology, disagg", nil, `plugins:
- type: core-metrics-extractor
  name: x
  parameters:
    engineLabelKey: example.com/engine
    defaultEngine: sglang
    engineConfigs:
    - name: vllm
      queuedRequestsSpec: vllm:num_requests_waiting
      customMetrics:
      - {attributeKey: p, metricSpec: vllm:a, optional: true}
      - {attributeKey: q, metricSpec: vllm:b}
- type: metrics-data-source
  parameters:
    path: /stats
- type: metrics-data-source
  name: m2
- type: precise-prefix-cache-producer
  parameters:
    tokenProcessorConfig:
      blockSize: 32
    kvEventsConfig:
      engineType: sglang
- type: topology-extractor
  parameters:
    zone: example.com/zone
- type: disagg-profile-handler
`, contract.Requirements{
			Extractors: []contract.MetricsExtractor{{Name: "x", EngineLabelKey: "example.com/engine", DefaultEngine: "sglang",
				Engines: []contract.EngineMapping{{Name: "vllm", Series: map[string]string{"queuedRequestsSpec": "vllm:num_requests_waiting"},
					Custom: []contract.CustomMetric{{Series: "vllm:a", Optional: true}, {Series: "vllm:b"}}}}}},
			MetricsSources: []contract.MetricsSource{{Name: "metrics-data-source", Path: "/stats"}, {Name: "m2", Path: "/metrics"}},
			PrefixIndexes:  []contract.PrefixIndex{{Name: "precise-prefix-cache-producer", BlockSize: 32, EngineType: "sglang"}},
			// The handler names no decider, so it requires the default producer's match info.
			ApproxPrefixIndexes: []contract.ApproxPrefixIndex{{Name: "approx-prefix-cache-producer", Implicit: true, FollowsEndpoint: true, FollowsHBM: true, FollowsOffload: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
			Topology: contract.Topology{Requested: true, Extractors: []contract.TopologyExtractor{{Name: "topology-extractor",
				Hostname: "kubernetes.io/hostname", Rack: "topology.kubernetes.io/rack", Zone: "example.com/zone", Region: "topology.kubernetes.io/region"}}},
			Disaggregates: true,
		}},
		{"session plugins", nil, `plugins:
- type: session-affinity-scorer
- type: session-affinity-filter
  name: f
  parameters:
    strategy: session_id
- type: session-affinity-scorer
  name: s2
  parameters:
    strategy: session_id
    sessionIdConfig:
      sources:
      - header: X-Tenant-Session
      - attribute: session-id
        producer: p
- type: session-affinity-scorer
  name: s3
  parameters:
    encodedEndpointHeaderConfig:
      header: x-pod
- type: session-id-producer
  name: p
  parameters:
    cookieName: sid
`, contract.Requirements{
			Extractors: []contract.MetricsExtractor{{Name: "core-metrics-extractor", Implicit: true, EngineLabelKey: "llm-d.ai/engine-type", DefaultEngine: "vllm"}},
			SessionIdentities: []contract.SessionIdentity{
				{Name: "session-affinity-scorer", Type: "session-affinity-scorer", Strategy: "encoded_endpoint_header", Header: "x-session-token"},
				{Name: "f", Type: "session-affinity-filter", Strategy: "session_id", Header: "x-session-id"},
				{Name: "s2", Type: "session-affinity-scorer", Strategy: "session_id", Header: "x-tenant-session"},
				{Name: "s2", Type: "session-affinity-scorer", Strategy: "session_id", Attribute: "session-id"},
				{Name: "s3", Type: "session-affinity-scorer", Strategy: "encoded_endpoint_header", Header: "x-pod"},
				{Name: "p", Type: "session-id-producer", Cookie: "sid"},
			},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			flags, err := parseFlags(append(tc.flags, defaultFlags...))
			if err != nil {
				t.Fatal(err)
			}
			if got := requirements(flags, readConfig([]byte(tc.cfg))); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("requirements =\n  %+v\nwant\n  %+v", got, tc.want)
			}
		})
	}
	flags, err := parseFlags(append([]string{"--total-queued-requests-metric=x"}, defaultFlags...))
	if err == nil {
		if got := requirements(flags, readConfig(nil)).MetricFlags; got["total-queued-requests-metric"] != "x" {
			t.Errorf("MetricFlags = %v", got)
		}
	} else if !strings.HasPrefix(err.Error(), "EPP flags: ") {
		t.Errorf("a legacy metric flag: %v", err)
	}
}

// TestPoolAndFlowControl: the pool's identity for both pool forms, and flow control's budget.
func TestPoolAndFlowControl(t *testing.T) {
	r, err := build(t, withConfig(""))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Pool().ID(); got != "Deployment.apps default/epp" {
		t.Errorf("standalone pool ID %q", got)
	}
	r, err = build(t, poolConfig(holdConfig))
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Pool().ID(); got != "InferencePool.inference.networking.k8s.io default/vllm" {
		t.Errorf("InferencePool ID %q", got)
	}
	if got, want := r.FlowControl(), (contract.FlowControl{Enabled: true, MaxQueueTTL: 2 * time.Second, ExpirySweep: time.Second}); got != want {
		t.Errorf("FlowControl = %+v, want %+v", got, want)
	}
	if !r.IdleSkippable() {
		t.Error("the hold configuration has no loop counting its own ticks")
	}
}

// TestPrefixCacheAffinityFilterIsHosted: the filter on its default TTFT source (the in-flight
// load, prefillThroughput) builds under a hosted runtime, as the router's prefix-affinity
// guide configures it; only the latency-predictor source is refused (TestNewRefusals).
func TestPrefixCacheAffinityFilterIsHosted(t *testing.T) {
	cfg := withConfig("plugins:\n- type: approx-prefix-cache-producer\n- type: inflight-load-producer\n" +
		"- type: prefix-cache-affinity-filter\n  parameters:\n    affinityThreshold: 0.5\n    maxTTFTPenaltyMs: 4500\n" +
		"    peakPrefillThroughput: 15000\n- type: token-load-scorer\n" +
		"schedulingProfiles:\n- name: default\n  plugins:\n  - pluginRef: prefix-cache-affinity-filter\n  - pluginRef: token-load-scorer\n")
	if _, err := build(t, cfg); err != nil {
		t.Fatalf("the default-source prefix-cache-affinity-filter is refused: %v", err)
	}
}

// TestAuditedAndRefusedTypesExist: every type the fork's audited list or refusal list names is a
// plugin type llm-d registers, or the type a plugin built from a registered factory reports in
// its TypedName (v1.0.0's static-usage-limit-policy reported static-usage-limit-policy-type). A name that is
// neither, such as one an llm-d release renamed, would leave the renamed type refused as not
// audited while the list still claims the audit. inference-sim's
// TestSupportedTypesAreHostedByTheFork reads the same list through New (RTR-4).
func TestAuditedAndRefusedTypesExist(t *testing.T) {
	r, err := build(t, poolConfig(holdConfig)) // registers the in-tree plugins and builds flow control
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]bool{}
	for _, typ := range embeddedPlugins(r.(*Router).emb.Config, r.(*Router).emb.Handle) {
		built[typ] = true
	}
	exists := func(typ string) bool {
		_, registered := fwkplugin.Registry[typ]
		return registered || built[typ]
	}
	for typ := range audited {
		if !exists(typ) {
			t.Errorf("audited type %q is neither registered nor reported by a built plugin", typ)
		}
	}
	for typ := range hostingReasons {
		if !exists(typ) {
			t.Errorf("refused type %q is neither registered nor reported by a built plugin", typ)
		}
	}
}
