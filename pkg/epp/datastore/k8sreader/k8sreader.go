/*
Copyright 2026 The Kubernetes Authors.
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

// Package k8sreader presents a controller-runtime reader as a datastore.PodReader. It is kept out
// of package datastore so that the datastore, which a router hosted in a simulator links, does not
// import the controller-runtime client.
package k8sreader

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Reader lists pods through a client.Reader.
type Reader struct{ client.Reader }

// Of returns r as a pod reader.
func Of(r client.Reader) Reader { return Reader{r} }

// ListPods lists the pods in namespace that match selector.
func (r Reader) ListPods(ctx context.Context, namespace string, selector labels.Selector) ([]corev1.Pod, error) {
	list := &corev1.PodList{}
	if err := r.List(ctx, list, &client.ListOptions{LabelSelector: selector, Namespace: namespace}); err != nil {
		return nil, err
	}
	return list.Items, nil
}
