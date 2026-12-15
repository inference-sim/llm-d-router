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

// Package reconcilers holds the logic that turns the router's own custom resources
// (InferenceObjective, InferenceModelRewrite) into datastore entries, as package controller's
// reconcilers do. It is a copy of their Reconcile methods and helpers that imports no Kubernetes
// client or controller machinery, so that a router hosted in a simulator can run them over the
// manifests it was given. Package controller stays as upstream has it. pkg/embed's tests run
// both over the same manifests and compare what each leaves in the datastore, so a release that
// changes one fails there until the other follows.
package reconcilers

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
)

// Object is a Kubernetes object: what controller-runtime calls client.Object.
type Object interface {
	metav1.Object
	runtime.Object
}

// Reader reads the objects a reconciler needs. Get fills obj from the object stored under key and
// returns an error satisfying apierrors.IsNotFound when there is none. List fills list, a pointer
// to a typed list, with the objects of the list's kind in namespace.
type Reader interface {
	Get(ctx context.Context, key types.NamespacedName, obj Object) error
	List(ctx context.Context, list runtime.Object, namespace string) error
}
