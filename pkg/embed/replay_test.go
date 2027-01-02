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
	"encoding/base64"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	k8stypes "k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"

	contract "github.com/llm-d/llm-d-router/blisembed"
	"github.com/llm-d/llm-d-router/blisembed/embedtest"

	"github.com/llm-d/llm-d-router/cmd/epp/runner"
	"github.com/llm-d/llm-d-router/pkg/common/hosting"
	fwkrequest "github.com/llm-d/llm-d-router/pkg/epp/framework/common/request"
	fwkdl "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/datalayer"
	fwkplugin "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"
	fwkrh "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/requesthandling"
	fwksched "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/scheduling"
	attrconcurrency "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/attribute/concurrency"
	attrprefix "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/datalayer/attribute/prefix"
	sessionutil "github.com/llm-d/llm-d-router/pkg/epp/framework/plugins/scheduling/util/sessionaffinity"
	"github.com/llm-d/llm-d-router/pkg/epp/scheduling"
)

// Decision replay (X4): for one recorded scheduling state, every decision the router makes on
// the hosted runtime is one the router on its default runtime (hosting.Real) can make.
//
// Each state is replayed on routers built for it alone, so no decision depends on an earlier
// one. A choice the default router makes by a random draw, by map order or by a tie is compared
// as a set: the default router is sampled until its distinct candidate sets stop growing, the
// hosted candidates (every profile that ran, with every weighted score) must equal one sample's,
// and the hosted picks must be ones the profile's picker can make from those scores.
// Picks are judged by the picker's rule and not by sampling: the default router breaks a tie by
// map iteration order, which is far from uniform, so sampling can miss a legal pick.
const (
	replayStates      = 6    // states per configuration
	replaySeeds       = 3    // hosted runs per state, one runtime seed each
	replayMinDraws    = 32   // default runs per state before the outcome set may be called stable
	replayStableDraws = 16   // runs without a new outcome that make the set stable
	replayMaxDraws    = 4000 // default runs per state before a hosted outcome is called unreachable
)

// replayCase is a configuration the corpus replays decisions on.
type replayCase struct {
	name string
	cfg  contract.Config
	spec poolSpec
	pd   bool
}

// replayExcluded are plugin types whose construction reaches outside the process under the
// default runtime (a tokenizer or KV-event subscriber), so a configuration naming one is not
// replayed.
var replayExcluded = []string{"token-producer", "precise-prefix-cache-producer"}

// replayInline covers plugin types the reference configurations do not schedule with.
var replayInline = []struct{ name, text string }{
	{"weighted-random-kv-running-lora", `plugins:
- type: kv-cache-utilization-scorer
- type: running-requests-size-scorer
- type: lora-affinity-scorer
- type: weighted-random-picker
  parameters:
    maxNumOfEndpoints: 2
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: kv-cache-utilization-scorer
  - pluginRef: running-requests-size-scorer
  - pluginRef: lora-affinity-scorer
  - pluginRef: weighted-random-picker
`},
	{"session-affinity", `plugins:
- type: session-affinity-filter
- type: session-affinity-scorer
- type: queue-scorer
- type: max-score-picker
  parameters:
    maxNumOfEndpoints: 2
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: session-affinity-filter
  - pluginRef: session-affinity-scorer
    weight: 3
  - pluginRef: queue-scorer
  - pluginRef: max-score-picker
`},
	{"label-utilization-load-aware", `plugins:
- type: label-selector-filter
  parameters:
    matchExpressions:
    - key: tier
      operator: NotIn
      values: ["cold"]
- type: utilization-filter
  parameters:
    conditions:
    - metric: kv-cache-utilization
      maxValue: 0.8
    fallbackOnEmpty: true
- type: load-aware-scorer
  parameters:
    threshold: 4
- type: max-score-picker
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: label-selector-filter
  - pluginRef: utilization-filter
  - pluginRef: load-aware-scorer
  - pluginRef: max-score-picker
`},
	{"prefix-affinity-exploration", `plugins:
- type: approx-prefix-cache-producer
- type: inflight-load-producer
- type: prefix-cache-affinity-filter
  parameters:
    affinityThreshold: 0.5
    explorationProbability: 0.3
- type: prefix-cache-scorer
- type: queue-scorer
- type: random-picker
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: prefix-cache-affinity-filter
  - pluginRef: prefix-cache-scorer
  - pluginRef: queue-scorer
  - pluginRef: random-picker
`},
	{"context-length-active-request-no-hit-lru", `plugins:
- type: approx-prefix-cache-producer
- type: inflight-load-producer
- type: context-length-aware
- type: active-request-scorer
- type: no-hit-lru-scorer
- type: max-score-picker
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: context-length-aware
  - pluginRef: active-request-scorer
  - pluginRef: no-hit-lru-scorer
  - pluginRef: max-score-picker
`},
}

// replayCases are the reference configurations (reference-configs/policies.json, each file
// with the flags and pod labels its entry requires) and replayInline.
func replayCases(t *testing.T) []replayCase {
	t.Helper()
	var out []replayCase
	for _, p := range readPolicies(t) {
		for _, f := range []struct {
			file *string
			pd   bool
		}{{p.Files.Colocated, false}, {p.Files.PD, true}} {
			if f.file == nil {
				continue
			}
			text := refConfig(t, *f.file)
			if slices.ContainsFunc(replayExcluded, func(typ string) bool { return strings.Contains(text, "type: "+typ) }) {
				continue
			}
			out = append(out, replayCase{name: *f.file, cfg: contract.Config{Flags: p.Requires.flags(), Config: []byte(text)},
				spec: p.Requires, pd: f.pd})
		}
	}
	for _, c := range replayInline {
		flags := append([]string{"--allow-experimental-plugins"}, defaultFlags...)
		out = append(out, replayCase{name: c.name, cfg: contract.Config{Flags: flags, Config: []byte(configHeader + c.text)}})
	}
	return out
}

// replayEndpoint is one endpoint of a recorded state.
type replayEndpoint struct {
	name    string
	labels  map[string]string
	metrics fwkdl.Metrics // UpdateTime is set to the runtime's now when the state is built
	match   int           // prefix blocks the endpoint holds, of the request's total
	tokens  int64         // in-flight tokens
	reqs    int64         // in-flight requests
	uncache int64         // uncached tokens of the request on this endpoint
}

// replayState is a recorded scheduling state: the endpoints the scheduler is given, with what
// the data layer and the producers recorded on them, and the request.
type replayState struct {
	model     string
	endpoints []replayEndpoint
	prompt    int // tokens
	blocks    int // prefix blocks of the prompt
	session   string
}

// draw returns one of vals.
func draw[T any](r *rand.Rand, vals ...T) T { return vals[r.IntN(len(vals))] }

// newReplayState draws a state for c. The values come from small sets, so that scores tie.
func newReplayState(c replayCase, r *rand.Rand) replayState {
	model := c.spec.Model
	if model == "" {
		model = "m"
	}
	s := replayState{model: model, prompt: draw(r, 64, 256, 1024, 4096)}
	s.blocks = s.prompt / 16
	add := func(name, role string) {
		labels := map[string]string{"llm-d.ai/inference-serving": "true"}
		maps.Copy(labels, c.spec.Labels["all"])
		if role != "" {
			labels["llm-d.ai/role"] = role
			maps.Copy(labels, c.spec.Labels[role])
		}
		if r.IntN(4) == 0 {
			labels["tier"] = "cold"
		}
		if r.IntN(2) == 0 {
			labels["llm-d.ai/context-length-range"] = draw(r, "0-512", "0-2048", "1024-8192", "2048-100000")
		}
		active := map[string]int{}
		if r.IntN(2) == 0 {
			active[model] = 1
		}
		s.endpoints = append(s.endpoints, replayEndpoint{
			name:   name,
			labels: labels,
			metrics: fwkdl.Metrics{
				WaitingQueueSize:    draw(r, 0, 0, 1, 3, 8),
				RunningRequestsSize: draw(r, 0, 2, 2, 6),
				KVCacheUsagePercent: draw(r, 0.1, 0.1, 0.5, 0.9),
				ActiveModels:        active,
				WaitingModels:       map[string]int{},
				MaxActiveModels:     draw(r, 1, 4),
				CacheBlockSize:      16,
			},
			match:   draw(r, 0, 0, s.blocks/2, s.blocks),
			tokens:  draw[int64](r, 0, 0, 512, 4096),
			reqs:    draw[int64](r, 0, 0, 1, 4),
			uncache: draw[int64](r, 0, 64, 1024),
		})
	}
	if c.pd {
		for i := range 2 + r.IntN(2) {
			add(fmt.Sprintf("10.0.1.%d", i+1), "prefill")
		}
		for i := range 2 + r.IntN(2) {
			add(fmt.Sprintf("10.0.2.%d", i+1), "decode")
		}
	} else {
		for i := range 3 + r.IntN(3) {
			add(fmt.Sprintf("10.0.3.%d", i+1), "")
		}
	}
	if r.IntN(2) == 0 {
		s.session = s.endpoints[r.IntN(len(s.endpoints))].name
	}
	return s
}

// replayKeys are the data keys the state's producer outputs are recorded under: the defaults,
// and the same keys for every producer instance the router holds.
type replayKeys struct{ prefix, load, uncached []fwkplugin.DataKey }

func keysOf(handle fwkplugin.Handle) replayKeys {
	k := replayKeys{
		prefix:   []fwkplugin.DataKey{attrprefix.PrefixCacheMatchInfoDataKey},
		load:     []fwkplugin.DataKey{attrconcurrency.InFlightLoadDataKey},
		uncached: []fwkplugin.DataKey{attrconcurrency.UncachedRequestTokensDataKey},
	}
	for name, p := range handle.GetAllPluginsWithNames() { // appends of independent keys
		switch p.TypedName().Type {
		case "approx-prefix-cache-producer":
			k.prefix = append(k.prefix, attrprefix.PrefixCacheMatchInfoDataKey.WithNonEmptyProducerName(name))
		case "inflight-load-producer":
			k.load = append(k.load, attrconcurrency.InFlightLoadDataKey.WithNonEmptyProducerName(name))
			k.uncached = append(k.uncached, attrconcurrency.UncachedRequestTokensDataKey.WithNonEmptyProducerName(name))
		}
	}
	return k
}

// build returns the state as the scheduler is given it, recorded at now.
func (s replayState) build(now time.Time, k replayKeys) (*fwksched.InferenceRequest, []fwksched.Endpoint) {
	eps := make([]fwksched.Endpoint, 0, len(s.endpoints))
	for _, e := range s.endpoints {
		m := e.metrics
		m.ActiveModels = maps.Clone(e.metrics.ActiveModels)
		m.WaitingModels = maps.Clone(e.metrics.WaitingModels)
		m.UpdateTime = now
		attrs := fwkdl.NewAttributes()
		for _, key := range k.prefix {
			attrs.Put(key, attrprefix.NewPrefixCacheMatchInfo(e.match, s.blocks, 16))
		}
		for _, key := range k.load {
			attrs.Put(key, &attrconcurrency.InFlightLoad{Tokens: e.tokens, Requests: e.reqs})
		}
		for _, key := range k.uncached {
			attrs.Put(key, &attrconcurrency.UncachedRequestTokens{Tokens: e.uncache})
		}
		eps = append(eps, fwksched.NewEndpoint(&fwkdl.EndpointMetadata{
			ID:      k8stypes.NamespacedName{Namespace: defaultNamespace, Name: e.name},
			Name:    e.name,
			Address: e.name,
			Port:    "8000",
			Labels:  maps.Clone(e.labels),
		}, &m, attrs))
	}
	tokens := make([]uint32, s.prompt)
	for i := range tokens {
		tokens[i] = uint32(i % 1000)
	}
	req := &fwksched.InferenceRequest{
		RequestID:   "replay",
		TargetModel: s.model,
		Headers:     map[string]string{},
		Body: &fwkrequest.InferenceRequestBody{
			Completions:      &fwkrequest.CompletionsRequest{Prompt: fwkrequest.Prompt{TokenIDs: [][]uint32{tokens}}},
			TokenizedRequest: &fwkrequest.TokenizedRequest{Prompts: []fwkrequest.PromptTokens{{TokenIDs: tokens}}},
		},
	}
	if s.session != "" {
		id := k8stypes.NamespacedName{Namespace: defaultNamespace, Name: s.session}.String()
		req.Headers[sessionutil.DefaultHeader] = base64.StdEncoding.EncodeToString([]byte(id))
	}
	return req, eps
}

// replayRouter is a scheduler as a router assembles it, with the context its decisions run on.
type replayRouter struct {
	ctx    context.Context
	sched  *scheduling.Scheduler
	config *scheduling.SchedulerConfig
	keys   replayKeys
	handle fwkplugin.Handle
}

func (r replayRouter) schedule(s replayState) (*fwksched.SchedulingResult, error) {
	req, eps := s.build(hosting.Now(r.ctx), r.keys)
	return r.sched.Schedule(r.ctx, req, eps)
}

// hostedRouter is the router New assembles on a host runtime seeded with seed, as BLIS runs it.
func hostedRouter(t *testing.T, c replayCase, seed int64) replayRouter {
	t.Helper()
	r, err := New(context.Background(), embedtest.NewRuntime(seed), c.cfg)
	if err != nil {
		t.Fatalf("%s: hosted router: %v", c.name, err)
	}
	t.Cleanup(r.Stop)
	emb := r.(*Router).emb
	return replayRouter{ctx: r.(*Router).ctx, sched: scheduling.NewSchedulerWithConfig(emb.Config.SchedulerConfig),
		config: emb.Config.SchedulerConfig, keys: keysOf(emb.Handle), handle: emb.Handle}
}

// defaultRouter is the router runner.Embed assembles from the same flags, configuration and pool
// on a context that carries no runtime, so every component runs on hosting.Real.
func defaultRouter(t *testing.T, c replayCase) replayRouter {
	t.Helper()
	flags, err := parseFlags(c.cfg.Flags)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := configBytes(flags.opts, c.cfg.Config); err != nil {
		t.Fatal(err)
	}
	res, err := parseManifests(newScheme(), c.cfg.Manifests, poolNamespace(flags.opts))
	if err != nil {
		t.Fatal(err)
	}
	pool, _, err := resolvePool(flags.opts, res)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(log.IntoContext(context.Background(), logr.Discard()))
	t.Cleanup(cancel)
	if hosting.From(ctx).Hosted() {
		t.Fatal("the default router's context carries a hosted runtime")
	}
	embedMu.Lock()
	ctrl.SetLogger(logr.Discard())
	emb, err := runner.Embed(ctx, runner.EmbedOptions{Options: flags.opts, Pool: pool})
	embedMu.Unlock()
	if err != nil {
		t.Fatalf("%s: default router: %v", c.name, err)
	}
	return replayRouter{ctx: ctx, sched: scheduling.NewSchedulerWithConfig(emb.Config.SchedulerConfig),
		config: emb.Config.SchedulerConfig, keys: keysOf(emb.Handle), handle: emb.Handle}
}

func TestPrefixCacheAwareAdmitterReplay(t *testing.T) {
	hosted, reference := newPrefixAdmissionRouters(t)
	indexes := hosted.r.Requirements().ApproxPrefixIndexes
	if len(indexes) != 1 || indexes[0].Name != defaultPrefixProducer || !indexes[0].Implicit || indexes[0].BlockTokens <= 0 {
		t.Fatalf("expected one implicit default prefix index with a positive block size, got %+v", indexes)
	}
	const blocks = 8
	blockSize := indexes[0].BlockTokens
	hot := longPrompt(0, blocks*blockSize)
	cold := slices.Clone(hot)
	cold[0]++ // A different first token invalidates the entire prefix.

	// One in-flight request reaches the 25% threshold and seeds the approximate index.
	_, pending := hosted.route(hot, true)
	defer pending.ResponseBody([]byte("{}"), true)

	if prefixAdmitted(t, hosted, reference, cold, 0, blockSize) {
		t.Error("cold prefix: expected rejection at the admission threshold")
	}
	if !prefixAdmitted(t, hosted, reference, hot, blocks, blockSize) {
		t.Error("hot prefix: expected admission at the same threshold")
	}
}

func newPrefixAdmissionRouters(t *testing.T) (*refPool, replayRouter) {
	t.Helper()
	const config = configHeader + `plugins:
- type: single-profile-handler
- type: inflight-load-producer
- type: concurrency-detector
  parameters: {maxConcurrency: 4, concurrencyMode: requests}
- type: prefix-cache-aware-admitter
  parameters: {saturationDetectorRef: concurrency-detector, shedThreshold: 0.25, minHitRatio: 0.75, shedStatusCode: 503}
- type: max-score-picker
schedulingProfiles:
- name: default
  plugins:
  - pluginRef: max-score-picker
flowControl:
  saturationDetector: {pluginRef: concurrency-detector}
`
	cfg := poolConfig(config)
	cfg.Flags = append(cfg.Flags, "--allow-experimental-plugins")
	reference := defaultRouter(t, replayCase{name: t.Name(), cfg: cfg})
	rt := embedtest.NewRuntime(1)
	r, err := New(t.Context(), rt, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Stop)
	if err := r.SetEndpoint(contract.Endpoint{Name: "pod", IP: "10.0.0.1", Port: 8000, Labels: map[string]string{"app": "vllm"}}, true); err != nil {
		t.Fatal(err)
	}
	hosted := &refPool{t: t, rt: rt, r: r, objective: embedtest.Sheddable}
	hosted.settle()
	return hosted, reference
}

// Only the reference admitter receives the expected block count. The hosted
// router must derive the match from the prompt on its normal request path.
func prefixAdmitted(t *testing.T, hosted *refPool, reference replayRouter, prompt []int, matchedBlocks, blockSize int) bool {
	t.Helper()
	state := replayState{model: "m", prompt: len(prompt), endpoints: []replayEndpoint{{name: "pod", reqs: 1}}}
	req, eps := state.build(hosting.Now(reference.ctx), replayKeys{load: reference.keys.load})
	req.Objectives.Priority = -2 // embedtest.Sheddable in testPool
	for i, token := range prompt {
		req.Body.Completions.Prompt.TokenIDs[0][i] = uint32(token) // also backs TokenizedRequest
	}
	for _, key := range reference.keys.prefix {
		eps[0].Put(key, attrprefix.NewPrefixCacheMatchInfo(matchedBlocks, len(prompt)/blockSize, blockSize))
	}

	admitter := reference.handle.Plugin("prefix-cache-aware-admitter").(fwkrh.Admitter)
	want := admitter.Admit(reference.ctx, req, eps)
	_, _, got := hosted.tryRoute(prompt, false)
	if want != nil {
		_, msg := classify(want)
		if got == nil || got.Kind != contract.Admission || got.Msg != msg {
			t.Errorf("%d matching blocks: default denied (%v), hosted rejection = %+v", matchedBlocks, want, got)
		}
	} else if got != nil {
		t.Errorf("%d matching blocks: default admitted, hosted rejection = %+v", matchedBlocks, got)
	}
	return got == nil
}

// pickerRule is what a profile's picker may return from its scored candidates.
type pickerRule struct {
	kind string // "max-score", "random" or "weighted-random"
	k    int    // maxNumOfEndpoints
}

// pickerRules reads each profile's picker from the assembled scheduler configuration.
func pickerRules(t *testing.T, cfg *scheduling.SchedulerConfig) map[string]pickerRule {
	t.Helper()
	out := map[string]pickerRule{}
	profiles := reflect.ValueOf(cfg).Elem().FieldByName("profiles")
	for it := profiles.MapRange(); it.Next(); {
		p := it.Value().Elem().Elem().FieldByName("picker").Elem() // *<picker type>
		var rule pickerRule
		switch p.Type().String() {
		case "*maxscore.MaxScorePicker":
			rule.kind = "max-score"
		case "*random.RandomPicker":
			rule.kind = "random"
		case "*weightedrandom.WeightedRandomPicker":
			rule.kind = "weighted-random"
		default:
			t.Fatalf("profile %s: picker %s has no replay rule", it.Key().String(), p.Type())
		}
		rule.k = int(p.Elem().FieldByName("maxNumOfEndpoints").Int())
		out[it.Key().String()] = rule
	}
	return out
}

// allows reports why picks are not a choice the rule's picker can make from scores, or "".
func (r pickerRule) allows(scores map[string]float64, picks []string) string {
	want := min(r.k, len(scores))
	if len(picks) != want {
		return fmt.Sprintf("picked %d endpoints, the picker picks %d of %d", len(picks), want, len(scores))
	}
	picked := map[string]bool{}
	for _, p := range picks {
		if _, ok := scores[p]; !ok {
			return fmt.Sprintf("picked %s, which is not a candidate", p)
		}
		if picked[p] {
			return fmt.Sprintf("picked %s twice", p)
		}
		picked[p] = true
	}
	switch r.kind {
	case "max-score":
		for i := 1; i < len(picks); i++ {
			if scores[picks[i]] > scores[picks[i-1]] {
				return fmt.Sprintf("picks %v are not in descending score order", picks)
			}
		}
		low := scores[picks[len(picks)-1]]
		for n, s := range scores {
			if !picked[n] && s > low {
				return fmt.Sprintf("picked %s (score %g) over %s (score %g)", picks[len(picks)-1], low, n, s)
			}
		}
	case "weighted-random":
		positive := 0
		for _, s := range scores {
			if s > 0 {
				positive++
			}
		}
		for i, p := range picks {
			if positive > 0 && scores[p] <= 0 && i < positive {
				return fmt.Sprintf("picked %s with score %g while an endpoint with a positive score was left", p, scores[p])
			}
		}
	}
	return ""
}

// forced reports whether the picker has one choice from scores.
func (r pickerRule) forced(scores map[string]float64) bool {
	if len(scores) <= 1 {
		return true
	}
	if r.kind != "max-score" {
		return false
	}
	sorted := slices.Sorted(maps.Values(scores))
	slices.Reverse(sorted)
	m := min(r.k, len(sorted))
	for i := 1; i < len(sorted) && i <= m; i++ {
		if sorted[i] == sorted[i-1] {
			return false // a tie among the picks orders them either way, or one at the cut picks either
		}
	}
	return true
}

// replayOutcome is a scheduling result in the terms the comparison uses.
type replayOutcome struct {
	err     string
	primary string
	scores  map[string]map[string]float64 // profile -> endpoint -> weighted score
	picks   map[string][]string           // profile -> picked endpoints, in order
}

func outcomeOf(res *fwksched.SchedulingResult, err error) replayOutcome {
	if err != nil {
		return replayOutcome{err: err.Error()}
	}
	o := replayOutcome{primary: res.PrimaryProfileName, scores: map[string]map[string]float64{}, picks: map[string][]string{}}
	for name, pr := range res.ProfileResults {
		if pr == nil {
			o.scores[name] = nil
			continue
		}
		s := map[string]float64{}
		for _, se := range pr.ScoredCandidates {
			s[se.GetMetadata().ID.Name] = se.Score
		}
		o.scores[name] = s
		for _, ep := range pr.TargetEndpoints {
			o.picks[name] = append(o.picks[name], ep.GetMetadata().ID.Name)
		}
	}
	return o
}

// candidates is the outcome without its picks: what the scheduler decided before any picker drew.
func (o replayOutcome) candidates() string {
	names := make([]string, 0, len(o.scores))
	for n := range o.scores {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	fmt.Fprintf(&b, "err=%q primary=%q", o.err, o.primary)
	for _, n := range names {
		eps := make([]string, 0, len(o.scores[n]))
		for e := range o.scores[n] {
			eps = append(eps, e)
		}
		sort.Strings(eps)
		fmt.Fprintf(&b, " %s{", n)
		for _, e := range eps {
			fmt.Fprintf(&b, "%s:%v ", e, o.scores[n][e])
		}
		b.WriteString("}")
	}
	return b.String()
}

// key is the whole outcome, picks included.
func (o replayOutcome) key() string {
	names := make([]string, 0, len(o.picks))
	for n := range o.picks {
		names = append(names, n)
	}
	sort.Strings(names)
	var k strings.Builder
	k.WriteString(o.candidates())
	for _, n := range names {
		fmt.Fprintf(&k, " %s=%v", n, o.picks[n])
	}
	return k.String()
}

// legal reports why the outcome's picks break the pickers' rules, or "".
func (o replayOutcome) legal(rules map[string]pickerRule) string {
	for name, picks := range o.picks {
		if why := rules[name].allows(o.scores[name], picks); why != "" {
			return fmt.Sprintf("profile %s: %s", name, why)
		}
	}
	return ""
}

// forced reports whether every profile's picker has one choice: the scores leave no tie it can break
// either way and no draw.
func (o replayOutcome) forced(rules map[string]pickerRule) bool {
	for name, scores := range o.scores {
		if !rules[name].forced(scores) {
			return false
		}
	}
	return true
}

// defaultOutcomes samples the default router on one state: the distinct candidate sets it
// reaches, each with the distinct outcomes seen for it.
type defaultOutcomes struct {
	r     replayRouter
	s     replayState
	rules map[string]pickerRule
	seen  map[string]map[string]bool // candidates -> outcome keys
	draws int
	t     *testing.T
}

func (d *defaultOutcomes) draw() {
	d.t.Helper()
	o := outcomeOf(d.r.schedule(d.s))
	if why := o.legal(d.rules); why != "" {
		d.t.Fatalf("the default router broke the replay's picker rule (the rule is wrong): %s\n%s", why, o.key())
	}
	c := o.candidates()
	if d.seen[c] == nil {
		d.seen[c] = map[string]bool{}
	}
	d.seen[c][o.key()] = true
	d.draws++
}

// stabilize draws until the candidate sets stop growing.
func (d *defaultOutcomes) stabilize() {
	for quiet := 0; d.draws < replayMinDraws || quiet < replayStableDraws; {
		before := len(d.seen)
		d.draw()
		if len(d.seen) == before {
			quiet++
		} else {
			quiet = 0
		}
	}
}

// reaches draws, up to replayMaxDraws, until the default router reaches the candidates c.
func (d *defaultOutcomes) reaches(c string) bool {
	for d.seen[c] == nil && d.draws < replayMaxDraws {
		d.draw()
	}
	return d.seen[c] != nil
}

// replayStats counts how the corpus's hosted decisions were compared.
type replayStats struct {
	states, decisions, exact, set int
	types                         map[string]bool
}

// TestDecisionReplay checks X4 on the corpus: on every recorded state, each hosted decision has
// the candidates and weighted scores of a decision the default router makes on the same state,
// and picks what that profile's picker can pick from them. A decision the default router always
// makes the same way must be made that way.
func TestDecisionReplay(t *testing.T) {
	st := replayStats{types: map[string]bool{}}
	for ci, c := range replayCases(t) {
		t.Run(c.name, func(t *testing.T) {
			for _, p := range readConfig(c.cfg.Config).plugins {
				st.types[p.Type] = true
			}
			for si := range replayStates {
				r := rand.New(rand.NewPCG(uint64(ci+1), uint64(si+1))) //#nosec G404 -- test corpus
				s := newReplayState(c, r)
				replayOne(t, c, s, fmt.Sprintf("state %d", si), uint64(ci*replayStates+si), &st)
			}
		})
	}
	types := make([]string, 0, len(st.types))
	for typ := range st.types {
		types = append(types, typ)
	}
	sort.Strings(types)
	t.Logf("replayed %d states, %d hosted decisions: %d deterministic and equal, %d compared as a set; plugin types: %s",
		st.states, st.decisions, st.exact, st.set, strings.Join(types, " "))
	if st.states < 100 {
		t.Errorf("the corpus has %d states, want at least 100", st.states)
	}
}

// replayOne replays one state on fresh routers: one default router, sampled, and replaySeeds
// hosted routers.
func replayOne(t *testing.T, c replayCase, s replayState, label string, seedBase uint64, st *replayStats) {
	t.Helper()
	def := defaultRouter(t, c)
	d := &defaultOutcomes{r: def, s: s, rules: pickerRules(t, def.config), seen: map[string]map[string]bool{}, t: t}
	d.stabilize()
	st.states++
	for k := range replaySeeds {
		h := hostedRouter(t, c, int64(seedBase*replaySeeds+uint64(k)+1))
		o := outcomeOf(h.schedule(s))
		st.decisions++
		cand := o.candidates()
		if !d.reaches(cand) {
			seen := make([]string, 0, len(d.seen))
			for c := range d.seen {
				seen = append(seen, c)
			}
			sort.Strings(seen)
			t.Errorf("%s, seed %d: the hosted router reached candidates the default router did not reach in %d runs\nhosted:  %s\ndefault: %s",
				label, k, d.draws, cand, strings.Join(seen, "\n         "))
			continue
		}
		if why := o.legal(d.rules); why != "" {
			t.Errorf("%s, seed %d: the hosted router made a pick the default router cannot make: %s\nhosted: %s", label, k, why, o.key())
			continue
		}
		if len(d.seen) == 1 && o.forced(d.rules) {
			st.exact++
			if !d.seen[cand][o.key()] {
				t.Errorf("%s, seed %d: the default router has one choice and the hosted router decides another\nhosted: %s", label, k, o.key())
			}
		} else {
			st.set++
		}
	}
}
