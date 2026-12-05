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
	"math/rand"
	"reflect"
	"testing"

	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apimachinery/pkg/runtime"
)

// TestApplyDefaultsMatchesAPIServer: applyDefaults is a copy of the API server's defaulting
// algorithm. On objects drawn from every shipped CRD schema, with each property present, absent or
// null, it gives exactly what the original gives.
func TestApplyDefaultsMatchesAPIServer(t *testing.T) {
	d, err := newCRDDefaulter()
	if err != nil {
		t.Fatal(err)
	}
	if len(d) == 0 {
		t.Fatal("no CRD schemas")
	}
	rng := rand.New(rand.NewSource(1))
	withDefaults := 0
	for gvk, s := range d {
		for i := 0; i < 300; i++ {
			obj, _ := draw(rng, s, 0).(map[string]any)
			if obj == nil {
				obj = map[string]any{}
			}
			want, got := runtime.DeepCopyJSON(obj), runtime.DeepCopyJSON(obj)
			defaulting.Default(want, s)
			applyDefaults(got, s)
			if !reflect.DeepEqual(want, got) {
				t.Fatalf("%v: input %v\nAPI server %v\ncopy       %v", gvk, obj, want, got)
			}
			if !reflect.DeepEqual(obj, want) {
				withDefaults++
			}
		}
	}
	if withDefaults == 0 {
		t.Error("no drawn object was changed by defaulting: the test does not exercise it")
	}
}

// draw returns a random JSON value of schema s: properties present, absent or null.
func draw(rng *rand.Rand, s *structuralschema.Structural, depth int) any {
	if s == nil || depth > 6 {
		return nil
	}
	if rng.Intn(10) == 0 {
		return nil
	}
	switch s.Type {
	case "object":
		out := map[string]any{}
		for k, p := range s.Properties {
			if rng.Intn(3) == 0 {
				continue
			}
			out[k] = draw(rng, &p, depth+1)
		}
		if s.AdditionalProperties != nil && s.AdditionalProperties.Structural != nil {
			for _, k := range []string{"x", "y"} {
				if rng.Intn(2) == 0 {
					out[k] = draw(rng, s.AdditionalProperties.Structural, depth+1)
				}
			}
		}
		return out
	case "array":
		n := rng.Intn(3)
		out := make([]any, n)
		for i := range out {
			out[i] = draw(rng, s.Items, depth+1)
		}
		return out
	case "integer":
		return int64(rng.Intn(5))
	case "number":
		return float64(rng.Intn(5))
	case "boolean":
		return rng.Intn(2) == 0
	default:
		return "s"
	}
}
