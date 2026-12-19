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

package metrics

import (
	"bytes"
	"maps"
	"sync"

	"github.com/cespare/xxhash/v2"
	lru "github.com/hashicorp/golang-lru/v2"
)

// wholeCacheSize bounds the kept scrape texts remembered whole: about one per endpoint.
const wholeCacheSize = 256

// wholeCache remembers the families of recent kept scrape texts, so that a server whose
// metrics did not change since an earlier scrape is not parsed again. A hit returns a new map
// holding the families the earlier parse returned, as a familyCache hit shares a family; a
// text that failed to parse is never remembered.
type wholeCache struct {
	once    sync.Once
	entries *lru.Cache[uint64, wholeEntry]
}

type wholeEntry struct {
	raw      []byte
	families PrometheusMetricMap
}

// wholeCacheOff turns the cache off; the package's tests of familyCache, which count fresh
// parses of repeated pages, run with it off.
var wholeCacheOff = false

func (w *wholeCache) parse(kept []byte, parse func() (PrometheusMetricMap, error)) (PrometheusMetricMap, error) {
	if wholeCacheOff {
		return parse()
	}
	w.once.Do(func() {
		entries, err := lru.New[uint64, wholeEntry](wholeCacheSize)
		if err != nil {
			panic(err) // only for a non-positive size
		}
		w.entries = entries
	})
	key := xxhash.Sum64(kept)
	if e, ok := w.entries.Get(key); ok && bytes.Equal(e.raw, kept) {
		return maps.Clone(e.families), nil
	}
	families, err := parse()
	if err == nil {
		w.entries.Add(key, wholeEntry{raw: bytes.Clone(kept), families: maps.Clone(families)})
	}
	return families, err
}
