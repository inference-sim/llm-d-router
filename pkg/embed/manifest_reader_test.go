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
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"sort"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	giev1 "sigs.k8s.io/gateway-api-inference-extension/api/v1"

	contract "github.com/llm-d/llm-d-router/blisembed"
	"github.com/llm-d/llm-d-router/blisembed/embedtest"

	apixv1 "github.com/llm-d/llm-d-router/apix/v1"
	"github.com/llm-d/llm-d-router/apix/v1alpha2"
	"github.com/llm-d/llm-d-router/pkg/common"
	"github.com/llm-d/llm-d-router/pkg/epp/controller"
	fwkdl "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/datalayer"
)

// The tests in this file compare the embedded router's Kubernetes-free paths against the path
// they replace: the router's own reconcilers reading a controller-runtime fake client that holds
// the manifests and the simulated pods.

// readerManifests has a labelled two-port pool, v1 objectives matched by reference, by selector
// and by neither (one with no priority), a v1alpha2 objective, one name in both versions, and
// rewrites for this pool and another.
const readerManifests = `apiVersion: inference.networking.k8s.io/v1
kind: InferencePool
metadata:
  name: vllm
  labels:
    tier: gold
spec:
  selector:
    matchLabels:
      app: vllm
  targetPorts:
  - number: 8000
  - number: 8001
  endpointPickerRef:
    name: epp
    port:
      number: 9002
---
apiVersion: llm-d.ai/v1
kind: InferenceObjective
metadata:
  name: by-ref
spec:
  priority: -2
  poolRefs:
  - name: vllm
---
apiVersion: llm-d.ai/v1
kind: InferenceObjective
metadata:
  name: by-selector
spec:
  priority: 3
  poolSelector:
    matchLabels:
      tier: gold
---
apiVersion: llm-d.ai/v1
kind: InferenceObjective
metadata:
  name: unset-priority
spec:
  poolRefs:
  - name: vllm
---
apiVersion: llm-d.ai/v1
kind: InferenceObjective
metadata:
  name: other-pool
spec:
  priority: 5
  poolRefs:
  - name: elsewhere
---
apiVersion: llm-d.ai/v1
kind: InferenceObjective
metadata:
  name: shared
spec:
  priority: 1
  poolRefs:
  - name: vllm
---
apiVersion: llm-d.ai/v1alpha2
kind: InferenceObjective
metadata:
  name: legacy
spec:
  priority: 7
  poolRef:
    name: vllm
---
apiVersion: llm-d.ai/v1alpha2
kind: InferenceObjective
metadata:
  name: shared
spec:
  priority: 9
  poolRef:
    name: vllm
---
apiVersion: llm-d.ai/v1alpha2
kind: InferenceModelRewrite
metadata:
  name: rw-here
spec:
  poolRef:
    group: inference.networking.k8s.io
    name: vllm
  rules:
  - matches:
    - model:
        value: m
    targets:
    - modelRewrite: m-v2
---
apiVersion: llm-d.ai/v1alpha2
kind: InferenceModelRewrite
metadata:
  name: rw-other
spec:
  poolRef:
    group: inference.networking.k8s.io
    name: elsewhere
  rules:
  - targets:
    - modelRewrite: x
`

func readerResources(t *testing.T) *resources {
	t.Helper()
	res, err := parseManifests(newScheme(), []byte(readerManifests), defaultNamespace)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// fakeOf is the fake client the embedded router held over the manifests.
func fakeOf(res *resources) client.Client {
	objs := res.objects()
	for i, o := range objs {
		objs[i] = o.DeepCopyObject().(client.Object) // the fake client's tracker writes the resource version into what it is given
	}
	return fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(objs...).Build()
}

// TestManifestReaderGetsWhatTheFakeClientGets: for every kind the reconcilers read and every
// name in the manifests plus a missing one, Get through the manifest reader returns what Get
// through the fake client returns: the same object (the fake client's invented resource version
// aside), or a not-found error for both. A name stored in one version is not found in the other.
func TestManifestReaderGetsWhatTheFakeClientGets(t *testing.T) {
	res := readerResources(t)
	reader, kube := newManifestReader(res), fakeOf(res)
	names := map[string]bool{"missing": true}
	for _, o := range res.objects() {
		names[o.GetName()] = true
	}
	kinds := []func() client.Object{
		func() client.Object { return &giev1.InferencePool{} },
		func() client.Object { return &apixv1.InferenceObjective{} },
		func() client.Object { return &v1alpha2.InferenceObjective{} },
		func() client.Object { return &v1alpha2.InferenceModelRewrite{} },
	}
	found := 0
	for _, newObj := range kinds {
		for name := range names {
			for _, ns := range []string{defaultNamespace, "other"} {
				key := types.NamespacedName{Namespace: ns, Name: name}
				want, got := newObj(), newObj()
				wantErr := kube.Get(context.Background(), key, want)
				gotErr := reader.Get(context.Background(), key, got)
				if apierrors.IsNotFound(wantErr) != apierrors.IsNotFound(gotErr) || (wantErr == nil) != (gotErr == nil) {
					t.Errorf("Get %T %s: fake client error %v, manifest reader error %v", want, key, wantErr, gotErr)
					continue
				}
				if wantErr != nil {
					continue
				}
				found++
				want.SetResourceVersion("")
				if !reflect.DeepEqual(want, got) {
					t.Errorf("Get %T %s:\nfake client     %+v\nmanifest reader %+v", want, key, want, got)
				}
			}
		}
	}
	if found != len(res.objects()) {
		t.Errorf("found %d objects, the manifests hold %d", found, len(res.objects()))
	}
}

// TestManifestReaderReturnsACopy: what a reconciler does to the object it read never reaches the
// next Get.
func TestManifestReaderReturnsACopy(t *testing.T) {
	reader := newManifestReader(readerResources(t))
	key := types.NamespacedName{Namespace: defaultNamespace, Name: "unset-priority"}
	first := &apixv1.InferenceObjective{}
	if err := reader.Get(context.Background(), key, first); err != nil {
		t.Fatal(err)
	}
	p := int32(4)
	first.Spec.Priority = &p
	first.Labels = map[string]string{"changed": "yes"}
	again := &apixv1.InferenceObjective{}
	if err := reader.Get(context.Background(), key, again); err != nil {
		t.Fatal(err)
	}
	if again.Spec.Priority != nil || again.Labels != nil {
		t.Errorf("a change to a returned object reached the store: priority %v labels %v", again.Spec.Priority, again.Labels)
	}
}

// TestManifestReaderRefusesWhatItDoesNotServe: a kind, an option or a List the reconcilers do
// not use is an error, never an empty or not-found answer.
func TestManifestReaderRefusesWhatItDoesNotServe(t *testing.T) {
	reader := newManifestReader(readerResources(t))
	ctx := context.Background()
	key := types.NamespacedName{Namespace: defaultNamespace, Name: "vllm"}
	for name, err := range map[string]error{
		"Get of a Pod":         reader.Get(ctx, key, &corev1.Pod{}),
		"Get of a Node":        reader.Get(ctx, types.NamespacedName{Name: "n"}, &corev1.Node{}),
		"Get with an option":   reader.Get(ctx, key, &giev1.InferencePool{}, &client.GetOptions{}),
		"List of objectives":   reader.List(ctx, &apixv1.InferenceObjectiveList{}, client.InNamespace(defaultNamespace)),
		"List with no options": reader.List(ctx, &giev1.InferencePoolList{}),
	} {
		if err == nil || apierrors.IsNotFound(err) {
			t.Errorf("%s: error %v, want a refusal", name, err)
		}
	}
}

// storedObjectives is the datastore's objectives, in name order, without resource versions.
func storedObjectives(r *Router) []*apixv1.InferenceObjective {
	all := r.emb.Datastore.ObjectiveGetAll()
	out := make([]*apixv1.InferenceObjective, 0, len(all))
	for _, o := range all {
		c := o.DeepCopy()
		c.ResourceVersion = ""
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func storedRewrites(r *Router) []*v1alpha2.InferenceModelRewrite {
	all := r.emb.Datastore.ModelRewriteGetAll()
	out := make([]*v1alpha2.InferenceModelRewrite, 0, len(all))
	for _, o := range all {
		c := o.DeepCopy()
		c.ResourceVersion = ""
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// reconcileThroughFake runs the router's objective and rewrite reconcilers over the fake client
// holding the manifests, as the embedded router did.
func reconcileThroughFake(t *testing.T, r *Router, res *resources) {
	t.Helper()
	kube := fakeOf(res)
	objRec := &controller.InferenceObjectiveReconciler{
		Reader: kube, Datastore: r.emb.Datastore, PoolGKNN: gknnOf(r),
		PriorityBandControlPlane: r.emb.ControlPlane, PrimaryV1: true,
		WatchV1Alpha2: res.served[schema.GroupVersion(v1alpha2.GroupVersion).WithKind("InferenceObjective")],
	}
	rwRec := &controller.InferenceModelRewriteReconciler{Reader: kube, Datastore: r.emb.Datastore, PoolGKNN: gknnOf(r)}
	for _, o := range res.objects() {
		req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}}
		var err error
		switch o.(type) {
		case *corev1.Node, *giev1.InferencePool:
		case *v1alpha2.InferenceModelRewrite:
			_, err = rwRec.Reconcile(r.ctx, req)
		default:
			_, err = objRec.Reconcile(r.ctx, req)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestObjectivesAndRewritesMatchTheFakeClientPath: the objectives and rewrites the datastore holds
// after New are the ones the same reconcilers store reading the fake client. The fake path runs
// after New on a second router: a reconcile replaces, adds or deletes each entry, so any entry
// the two paths disagree on differs between the routers.
func TestObjectivesAndRewritesMatchTheFakeClientPath(t *testing.T) {
	cfg := contract.Config{Flags: []string{"--pool-name=vllm"}, Config: []byte(routeConfig), Manifests: []byte(readerManifests)}
	got, err := build(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := build(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	reconcileThroughFake(t, ref.(*Router), readerResources(t))
	gotObj, wantObj := storedObjectives(got.(*Router)), storedObjectives(ref.(*Router))
	names := make([]string, 0, len(gotObj))
	for _, o := range gotObj {
		names = append(names, o.Name)
	}
	if want := []string{"by-ref", "by-selector", "legacy", "shared", "unset-priority"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("the datastore holds objectives %v, want %v", names, want)
	}
	if !reflect.DeepEqual(gotObj, wantObj) {
		t.Errorf("objectives:\nmanifest reader %s\nfake client     %s", asJSON(gotObj), asJSON(wantObj))
	}
	gotRw, wantRw := storedRewrites(got.(*Router)), storedRewrites(ref.(*Router))
	if len(gotRw) != 1 {
		t.Fatalf("the datastore holds %d rewrites; the manifests target the pool with 1", len(gotRw))
	}
	if !reflect.DeepEqual(gotRw, wantRw) {
		t.Errorf("rewrites:\nmanifest reader %s\nfake client     %s", asJSON(gotRw), asJSON(wantRw))
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func gknnOf(r *Router) common.GKNN {
	return common.GKNN{
		NamespacedName: types.NamespacedName{Namespace: r.pool.Namespace, Name: r.pool.Name},
		GroupKind:      schema.GroupKind{Group: r.pool.Group, Kind: r.pool.Kind},
	}
}

// fakePods is the embedded router's pod path through the fake client and the router's pod
// reconciler: SetEndpoint and RemoveEndpoint as they were written against a client.Client.
type fakePods struct {
	r    *Router
	kube client.Client
	rec  *controller.PodReconciler
}

func newFakePods(r *Router) *fakePods {
	kube := fake.NewClientBuilder().WithScheme(newScheme()).Build()
	return &fakePods{r: r, kube: kube, rec: &controller.PodReconciler{Reader: kube, Datastore: r.emb.Datastore}}
}

func (f *fakePods) reconcile(pod *corev1.Pod, matched bool) error {
	if !matched && !f.r.emb.Datastore.PoolLabelsMatch(pod.Labels) {
		return nil
	}
	_, err := f.rec.Reconcile(f.r.ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}})
	return err
}

func (f *fakePods) set(ep contract.Endpoint, ready bool) error {
	r := f.r
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	if err := r.checkPod(ep.Name, ep.Labels); err != nil {
		return err
	}
	pod, ok := r.endpoints[ep.Name]
	if !ok {
		pod = &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: ep.Name, Namespace: r.pool.Namespace, Labels: maps.Clone(ep.Labels)},
			Spec:       corev1.PodSpec{NodeName: ep.NodeName},
			Status: corev1.PodStatus{PodIP: ep.IP, HostIP: ep.IP, Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: status}}},
		}
		if err := f.kube.Create(r.ctx, pod); err != nil {
			return err
		}
		r.endpoints[ep.Name] = pod
		if err := r.notifyPod(fwkdl.EventAddOrUpdate, pod); err != nil {
			return err
		}
		return f.reconcile(pod, false)
	}
	matched := r.emb.Datastore.PoolLabelsMatch(pod.Labels)
	metaChanged := !maps.Equal(pod.Labels, ep.Labels) || pod.Spec.NodeName != ep.NodeName
	statusChanged := pod.Status.PodIP != ep.IP || !podReady(pod, status)
	if !metaChanged && !statusChanged {
		return nil
	}
	if metaChanged {
		pod.Labels = maps.Clone(ep.Labels)
		pod.Spec.NodeName = ep.NodeName
		if err := f.kube.Update(r.ctx, pod); err != nil {
			return err
		}
	}
	if statusChanged {
		pod.Status.PodIP, pod.Status.HostIP = ep.IP, ep.IP
		pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: status}}
		if err := f.kube.Status().Update(r.ctx, pod); err != nil {
			return err
		}
	}
	if err := r.notifyPod(fwkdl.EventAddOrUpdate, pod); err != nil {
		return err
	}
	return f.reconcile(pod, matched)
}

func (f *fakePods) remove(name string) error {
	r := f.r
	pod, ok := r.endpoints[name]
	if !ok {
		return nil
	}
	delete(r.endpoints, name)
	matched := r.emb.Datastore.PoolLabelsMatch(pod.Labels)
	if err := f.kube.Delete(r.ctx, pod); err != nil {
		return err
	}
	if err := f.reconcile(pod, matched); err != nil {
		return err
	}
	return r.notifyPod(fwkdl.EventDelete, pod)
}

// storedEndpoints is the datastore's endpoints, in ID order.
func storedEndpoints(r *Router) []fwkdl.EndpointMetadata {
	all := r.emb.Datastore.PodList(func(fwkdl.Endpoint) bool { return true })
	out := make([]fwkdl.EndpointMetadata, 0, len(all))
	for _, ep := range all {
		out = append(out, *ep.GetMetadata())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	return out
}

// podStep is one change to the simulated pods.
type podStep struct {
	name   string
	ep     contract.Endpoint
	ready  bool
	remove bool
}

func servingPod(name, ip, node string, labels map[string]string) contract.Endpoint {
	l := map[string]string{"app": "vllm"}
	maps.Copy(l, labels)
	return contract.Endpoint{Name: name, IP: ip, Port: 8000, NodeName: node, Labels: l}
}

// podSteps creates, readies, unreadies, relabels in and out of the pool's selector, moves,
// re-addresses, removes and re-creates pods, and removes one that does not exist.
var podSteps = []podStep{
	{name: "create a ready pod", ep: servingPod("a", "10.0.0.1", "n1", nil), ready: true},
	{name: "create a pod not ready", ep: servingPod("b", "10.0.0.2", "n1", nil)},
	{name: "create a pod the pool does not select", ep: contract.Endpoint{Name: "c", IP: "10.0.0.3", Port: 8000, Labels: map[string]string{"app": "other"}}, ready: true},
	{name: "ready the second pod", ep: servingPod("b", "10.0.0.2", "n1", nil), ready: true},
	{name: "no change", ep: servingPod("b", "10.0.0.2", "n1", nil), ready: true},
	{name: "unready the first pod", ep: servingPod("a", "10.0.0.1", "n1", nil)},
	{name: "ready it again on a new address", ep: servingPod("a", "10.0.0.11", "n1", nil), ready: true},
	{name: "add a label", ep: servingPod("b", "10.0.0.2", "n1", map[string]string{"llm-d.ai/role": "decode"}), ready: true},
	{name: "move to another node", ep: servingPod("b", "10.0.0.2", "n2", map[string]string{"llm-d.ai/role": "decode"}), ready: true},
	{name: "relabel out of the selector", ep: contract.Endpoint{Name: "b", IP: "10.0.0.2", Port: 8000, NodeName: "n2", Labels: map[string]string{"app": "other"}}, ready: true},
	{name: "relabel into the selector", ep: contract.Endpoint{Name: "c", IP: "10.0.0.3", Port: 8000, Labels: map[string]string{"app": "vllm"}}, ready: true},
	{name: "relabel and unready at once", ep: contract.Endpoint{Name: "c", IP: "10.0.0.3", Port: 8000, Labels: map[string]string{"app": "vllm", "x": "y"}}},
	{name: "remove a ready pod", ep: contract.Endpoint{Name: "a"}, remove: true},
	{name: "remove a pod the pool does not select", ep: contract.Endpoint{Name: "b"}, remove: true},
	{name: "remove a pod that does not exist", ep: contract.Endpoint{Name: "zz"}, remove: true},
	{name: "re-create a removed pod", ep: servingPod("a", "10.0.0.21", "n3", nil), ready: true},
	{name: "remove a pod not ready", ep: contract.Endpoint{Name: "c"}, remove: true},
	{name: "create a third ready pod", ep: servingPod("d", "10.0.0.4", "n1", nil), ready: true},
}

// TestPodsMatchTheFakeClientPath: the same pod changes, applied through SetEndpoint and
// RemoveEndpoint and through the fake client and the router's pod reconciler, leave the same
// endpoints in the datastore after every step, and the two routers then route the same requests
// to the same endpoints.
func TestPodsMatchTheFakeClientPath(t *testing.T) {
	engines := func(r *http.Request) (*http.Response, error) {
		return embedtest.Respond(r, http.StatusOK, "text/plain", "# TYPE vllm:num_requests_waiting gauge\nvllm:num_requests_waiting{model_name=\"m\"} 0\n"), nil
	}
	cfg := contract.Config{Flags: []string{"--pool-name=vllm"}, Config: []byte(routeConfig), Manifests: []byte(readerManifests)}
	start := func() (*Router, *embedtest.Runtime) {
		rt := embedtest.NewRuntime(1)
		rt.Engines = engines
		r, err := New(context.Background(), rt, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(r.Stop)
		return r.(*Router), rt
	}
	got, gotRT := start()
	ref, refRT := start()
	legacy := newFakePods(ref)
	for _, s := range podSteps {
		var gotErr, refErr error
		if s.remove {
			gotErr, refErr = got.RemoveEndpoint(s.ep.Name), legacy.remove(s.ep.Name)
		} else {
			gotErr, refErr = got.SetEndpoint(s.ep, s.ready), legacy.set(s.ep, s.ready)
		}
		if gotErr != nil || refErr != nil {
			t.Fatalf("%s: error %v, fake client path error %v", s.name, gotErr, refErr)
		}
		g, w := storedEndpoints(got), storedEndpoints(ref)
		if !reflect.DeepEqual(g, w) {
			t.Fatalf("%s: datastore endpoints\n%s\nfake client path\n%s", s.name, asJSON(g), asJSON(w))
		}
	}
	if n := len(storedEndpoints(got)); n != 4 {
		t.Fatalf("the datastore holds %d endpoints after the steps, want 4 (two ready pods, two ports)", n)
	}
	gotRT.Settle()
	refRT.Settle()
	gotRT.Advance(200 * time.Millisecond)
	refRT.Advance(200 * time.Millisecond)
	route := func(r *Router, rt *embedtest.Runtime, id string) string {
		body, _ := json.Marshal(map[string]any{"model": "m", "prompt": []int{1, 2, 3}, "max_tokens": 4})
		var out string
		r.Route(context.Background(), contract.Request{ID: id, Path: "/v1/completions", Body: body}, func(_ contract.Flight, d contract.Decision, rej *contract.Rejection) {
			if rej != nil {
				out = fmt.Sprintf("rejected %+v", *rej)
				return
			}
			out = d.Endpoint
		})
		rt.Settle()
		rt.Advance(0)
		return out
	}
	endpoints := map[string]bool{}
	for i := range 20 {
		id := fmt.Sprintf("r%d", i)
		g, w := route(got, gotRT, id), route(ref, refRT, id)
		if g != w {
			t.Errorf("request %s: routed to %q, fake client path routed to %q", id, g, w)
		}
		endpoints[g] = true
	}
	if len(endpoints) < 2 {
		t.Errorf("20 requests reached %v; the comparison needs more than one endpoint in play", endpoints)
	}
}
