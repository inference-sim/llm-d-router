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
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	contract "github.com/llm-d/llm-d-router/blisembed"
	"github.com/llm-d/llm-d-router/blisembed/embedtest"
)

// kvSourceConfig is the certus-fetch profile's shape cut down: the precise producer indexes the
// engines' KV events, the queue scorer places the request, and p2p-source-producer names a peer
// whose CPU tier out-caches the computing pod by at least one block.
const kvSourceConfig = `apiVersion: llm-d.ai/v1alpha1
kind: EndpointPickerConfig
plugins:
- type: token-producer
  parameters:
    modelName: m
    vllm:
      url: http://render.embedtest.local:8000
- type: precise-prefix-cache-producer
  parameters:
    tokenProcessorConfig:
      blockSizeTokens: 16
    kvEventsConfig:
      zmqEndpoint: tcp://0.0.0.0:5557
    indexerConfig:
      kvBlockIndexConfig:
        enableMetrics: false
- type: p2p-source-producer
  parameters:
    prefixMatchInfoProducerName: precise-prefix-cache-producer
    prefillProfileName: default
    minCachedTokenDelta: 16
- type: queue-scorer
- type: max-score-picker
- type: single-profile-handler
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: queue-scorer
  - pluginRef: max-score-picker
`

// kvSourceFlags state the Alpha opt-in as llm-d's router chart renders router.epp.flags
// allow-experimental-plugins: true.
var kvSourceFlags = append([]string{"--allow-experimental-plugins=true"}, defaultFlags...)

// newKVSourcePool is two endpoints: the source, 10.0.0.1, reports a deep waiting queue so the
// queue scorer computes every request on 10.0.0.2, and its engine has published the blocks of
// prompt to its CPU tier.
func newKVSourcePool(t *testing.T, prompt []int) *refPool {
	t.Helper()
	rt := embedtest.NewRuntime(1)
	waiting := map[string]int{"10.0.0.1": 8}
	rt.Engines = func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/v1/completions/render") {
			return renderEngines(r)
		}
		body := fmt.Sprintf("# TYPE vllm:num_requests_waiting gauge\nvllm:num_requests_waiting{model_name=\"m\"} %d\n", waiting[r.URL.Hostname()])
		return embedtest.Respond(r, http.StatusOK, "text/plain", body), nil
	}
	r, err := New(context.Background(), rt, contract.Config{Flags: kvSourceFlags, Config: []byte(kvSourceConfig)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Stop)
	for _, ip := range []string{"10.0.0.1", "10.0.0.2"} {
		if err := r.SetEndpoint(contract.Endpoint{Name: ip, IP: ip, Port: 8000,
			Labels: map[string]string{"llm-d.ai/inference-serving": "true"}}, true); err != nil {
			t.Fatal(err)
		}
	}
	p := &refPool{t: t, rt: rt, r: r}
	p.settle()
	tokens := make([]uint32, len(prompt))
	for i, tok := range prompt {
		tokens[i] = uint32(tok)
	}
	hashes := make([]uint64, len(prompt)/16)
	for i := range hashes {
		hashes[i] = uint64(7000 + i)
	}
	ev := []contract.KVEvent{
		contract.BlockStored{Hashes: hashes, Tokens: tokens[:len(hashes)*16], BlockSize: 16},
		contract.BlockStored{Hashes: hashes, BlockSize: 16, Tier: "cpu"},
	}
	if err := r.IngestKVEvents(context.Background(), "10.0.0.1:8000", "m", contract.KVBatch{Timestamp: embedtest.Epoch, Events: ev}); err != nil {
		t.Fatal(err)
	}
	p.settle()
	return p
}

// TestKVSourceReachesTheDecision: p2p-source-producer's header names the endpoint holding the
// prompt's blocks in its CPU tier, and the decision carries it as KVSource; the request is
// computed elsewhere. A prompt no endpoint caches names no source.
func TestKVSourceReachesTheDecision(t *testing.T) {
	prompt := longPrompt(3, 256)
	p := newKVSourcePool(t, prompt)
	d, _ := p.route(prompt, false)
	if d.Endpoint != "10.0.0.2:8000" {
		t.Fatalf("computed on %q, want 10.0.0.2:8000 (the queue scorer avoids the busy source)", d.Endpoint)
	}
	if d.KVSource != "10.0.0.1:8000" {
		t.Errorf("KVSource = %q, want 10.0.0.1:8000", d.KVSource)
	}
	if d, _ := p.route(longPrompt(4, 256), false); d.KVSource != "" {
		t.Errorf("an uncached prompt names KVSource %q, want none", d.KVSource)
	}
}

// TestKVSourceIsDeterministic: two routers fed the same events decide the same request alike,
// source included.
func TestKVSourceIsDeterministic(t *testing.T) {
	prompt := longPrompt(5, 256)
	a, _ := newKVSourcePool(t, prompt).route(prompt, false)
	b, _ := newKVSourcePool(t, prompt).route(prompt, false)
	if a.Endpoint != b.Endpoint || a.KVSource != b.KVSource {
		t.Errorf("first run %q from %q, second %q from %q", a.Endpoint, a.KVSource, b.Endpoint, b.KVSource)
	}
}

// TestP2PSourceProducerNeedsTheExperimentalFlag: the producer is registered Alpha, so the
// configuration loads with the flag the real router values set and is refused without it, as the
// router's runner refuses it.
func TestP2PSourceProducerNeedsTheExperimentalFlag(t *testing.T) {
	cfg := contract.Config{Flags: defaultFlags, Config: []byte(kvSourceConfig)}
	cfg.Allow = func(string) (bool, string) { return true, "" }
	_, err := build(t, cfg)
	var re *contract.RefusalError
	if err == nil || errors.As(err, &re) || !strings.Contains(err.Error(), "allow-experimental-plugins") {
		t.Fatalf("without the flag: want the Alpha stability refusal, got %v", err)
	}
	cfg.Flags = kvSourceFlags
	if _, err := build(t, cfg); err != nil {
		t.Fatalf("with --allow-experimental-plugins=true: %v", err)
	}
}
