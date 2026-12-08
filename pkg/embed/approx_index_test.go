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
	"testing"

	contract "github.com/llm-d/llm-d-router/blisembed"
)

// The approximate prefix index's facts are the plugin's own: its defaults (autoTune on, 31250
// entries, 64-token blocks), an explicit capacity and block size, the 64-token floor, and the
// deprecated blockSize spelling.
func TestApproxIndexFactsApplyThePluginsDefaults(t *testing.T) {
	for name, tc := range map[string]struct {
		params map[string]any
		want   contract.ApproxPrefixIndex
	}{
		"defaults": {nil, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
		"explicit": {map[string]any{"autoTune": false, "lruCapacityPerServer": float64(1000), "blockSizeTokens": float64(128)},
			contract.ApproxPrefixIndex{Name: "p", EntriesPerEndpoint: 1000, BlockTokens: 128, MinBlockTokens: 64}},
		"floored":    {map[string]any{"blockSizeTokens": float64(16)}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, EntriesPerEndpoint: 31250, BlockTokens: 64, MinBlockTokens: 64}},
		"deprecated": {map[string]any{"blockSize": float64(256)}, contract.ApproxPrefixIndex{Name: "p", FollowsEndpoint: true, EntriesPerEndpoint: 31250, BlockTokens: 256, MinBlockTokens: 64}},
	} {
		if got := approxIndexFacts("p", tc.params); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}
