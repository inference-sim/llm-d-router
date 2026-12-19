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

import "fmt"

// A scrape looks up every family its mapping names, and an engine that does not publish an
// optional one (the deferred queue) fails the lookup on every scrape. Its error is usually
// dropped or logged only when debug logging is on, so these errors format their message when
// it is read, not when they are made. The text is the one fmt.Errorf gave.

// familyNotFound is extractFamily's error for a family the scrape does not have.
type familyNotFound Spec

func (e *familyNotFound) Error() string {
	return fmt.Sprintf("metric family %q not found", e.Name)
}

// noMatch is the error for a family none of whose series matches the spec.
type noMatch struct {
	spec *Spec
	rank rankFilter
}

func (e *noMatch) Error() string { return e.spec.formatNoMatch(e.rank).Error() }

func (spec *Spec) noMatchError(rank rankFilter) error { return &noMatch{spec: spec, rank: rank} }
