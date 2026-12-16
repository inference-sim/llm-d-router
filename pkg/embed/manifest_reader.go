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
	"fmt"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/json"
	"sigs.k8s.io/controller-runtime/pkg/client"
	giev1 "sigs.k8s.io/gateway-api-inference-extension/api/v1"

	apixv1 "github.com/llm-d/llm-d-router/apix/v1"
	"github.com/llm-d/llm-d-router/apix/v1alpha2"
)

// manifestReader is the client.Reader the router's InferenceObjective and InferenceModelRewrite
// reconcilers read the manifests through. It serves exactly what those reconcilers ask of it
// when New reconciles the manifests: Get, with no options, of an InferencePool, an
// InferenceObjective (v1 or v1alpha2) or an InferenceModelRewrite by namespace and name. Any
// other kind, any option and any List is refused with an error naming it, so a reconciler that
// starts to need more fails loudly instead of reading an empty store.
//
// It answers as the controller-runtime fake client over the same objects does: each version of
// a kind is its own collection (a v1 InferenceObjective is not found as v1alpha2), a missing
// object is apierrors.IsNotFound, and a Get fills the caller's object with a JSON copy of the
// stored one, with TypeMeta and managed fields empty. The only difference is the resource
// version the fake client invents ("999"), which nothing in the router reads.
type manifestReader struct {
	objects map[reflect.Type]map[types.NamespacedName]client.Object
}

var _ client.Reader = (*manifestReader)(nil)

// manifestKinds are the kinds the reconcilers read, with the group and resource a not-found
// error names.
var manifestKinds = map[reflect.Type]schema.GroupResource{
	reflect.TypeFor[*giev1.InferencePool]():            {Group: giev1.GroupVersion.Group, Resource: "inferencepools"},
	reflect.TypeFor[*apixv1.InferenceObjective]():      {Group: apixv1.GroupVersion.Group, Resource: "inferenceobjectives"},
	reflect.TypeFor[*v1alpha2.InferenceObjective]():    {Group: v1alpha2.GroupVersion.Group, Resource: "inferenceobjectives"},
	reflect.TypeFor[*v1alpha2.InferenceModelRewrite](): {Group: v1alpha2.GroupVersion.Group, Resource: "inferencemodelrewrites"},
}

// newManifestReader holds the manifests' pools, objectives and rewrites. Later objects with the
// same kind, namespace and name replace earlier ones.
func newManifestReader(res *resources) *manifestReader {
	m := &manifestReader{objects: map[reflect.Type]map[types.NamespacedName]client.Object{}}
	add := func(o client.Object) {
		t := reflect.TypeOf(o)
		if m.objects[t] == nil {
			m.objects[t] = map[types.NamespacedName]client.Object{}
		}
		m.objects[t][client.ObjectKeyFromObject(o)] = o
	}
	for _, o := range res.pools {
		add(o)
	}
	for _, o := range res.objectives {
		add(o)
	}
	for _, o := range res.objectivesV1a2 {
		add(o)
	}
	for _, o := range res.rewrites {
		add(o)
	}
	return m
}

// Get implements client.Reader.
func (m *manifestReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	t := reflect.TypeOf(obj)
	gr, ok := manifestKinds[t]
	if !ok {
		return fmt.Errorf("embedded router: the manifest reader does not serve Get of %s", t)
	}
	if len(opts) > 0 {
		return fmt.Errorf("embedded router: the manifest reader does not support Get options (%T)", opts[0])
	}
	stored, ok := m.objects[t][key]
	if !ok {
		return apierrors.NewNotFound(gr, key.Name)
	}
	j, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	reflect.ValueOf(obj).Elem().SetZero()
	if err := json.Unmarshal(j, obj); err != nil {
		return err
	}
	obj.GetObjectKind().SetGroupVersionKind(schema.GroupVersionKind{})
	obj.SetManagedFields(nil)
	return nil
}

// List implements client.Reader. The reconcilers list only from the watches a deployed router
// sets up, which an embedded router never starts.
func (m *manifestReader) List(_ context.Context, list client.ObjectList, _ ...client.ListOption) error {
	return fmt.Errorf("embedded router: the manifest reader does not serve List of %T", list)
}
