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
	"sync"

	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// textParsers recycles the text parsers parseMetrics uses. TextToMetricFamilies resets a parser
// before every parse (a fresh result map, its reader reset onto the new input) and returns a map
// it never touches again, so a reused parser parses as a new one does, without allocating its
// 4 KiB read buffer on every scrape. A parser is used by one call at a time.
var textParsers = sync.Pool{New: func() any {
	p := expfmt.NewTextParser(model.LegacyValidation)
	return &p
}}
