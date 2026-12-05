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

package reconcilers

import (
	"cmp"
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/log"
	v1 "sigs.k8s.io/gateway-api-inference-extension/api/v1"

	apixv1 "github.com/llm-d/llm-d-router/apix/v1"
	"github.com/llm-d/llm-d-router/apix/v1alpha2"
	"github.com/llm-d/llm-d-router/pkg/common"
	logutil "github.com/llm-d/llm-d-router/pkg/common/observability/logging"
	"github.com/llm-d/llm-d-router/pkg/epp/datastore"
	"github.com/llm-d/llm-d-router/pkg/epp/flowcontrol/contracts"
)

// Objective reconciles InferenceObjectives into the datastore. The fields are those of
// controller.InferenceObjectiveReconciler.
type Objective struct {
	Reader
	Datastore                datastore.Datastore
	PoolGKNN                 common.GKNN
	PriorityBandControlPlane contracts.PriorityBandControlPlane
	// PrimaryV1 selects v1 as the served primary. Otherwise v1alpha2 (or
	// the legacy group) is served.
	PrimaryV1 bool
	// WatchV1Alpha2 watches llm-d.ai/v1alpha2 alongside a v1 primary and
	// converts matches at the edge. Set only when both are served; v1 is
	// evaluated first.
	WatchV1Alpha2 bool
}

// Reconcile normalizes served versions to the v1 shape and evaluates
// each once, primary first. The first match wins; shared names across
// versions must not be dual-written (see SecondaryObjectiveGV).
func (c *Objective) Reconcile(ctx context.Context, req types.NamespacedName) error {
	logger := log.FromContext(ctx).V(logutil.DEFAULT)
	ctx = log.IntoContext(ctx, logger)

	logger.Info("Reconciling InferenceObjective")

	var candidates []*apixv1.InferenceObjective
	if c.PrimaryV1 {
		v1obj := &apixv1.InferenceObjective{}
		if err := c.Get(ctx, req, v1obj); err != nil {
			if !errors.IsNotFound(err) {
				return fmt.Errorf("unable to get InferenceObjective - %w", err)
			}
		} else if v1obj.DeletionTimestamp.IsZero() {
			candidates = append(candidates, v1obj)
		}
		if c.WatchV1Alpha2 {
			legacy := &v1alpha2.InferenceObjective{}
			if err := c.Get(ctx, req, legacy); err != nil {
				if !errors.IsNotFound(err) {
					return fmt.Errorf("unable to get InferenceObjective - %w", err)
				}
			} else if legacy.DeletionTimestamp.IsZero() && legacy.Spec.PoolRef.Name != "" {
				// Under None conversion both Gets read the same stored
				// object; an empty poolRef means the v1alpha2 view of an
				// object authored through v1, which the primary candidate
				// already carries.
				logger.Info("DEPRECATION: llm-d.ai/v1alpha2/InferenceObjective is deprecated",
					"replacement", "llm-d.ai/v1/InferenceObjective")
				candidates = append(candidates, apixv1.ConvertFromV1Alpha2(legacy))
			}
		}
	} else {
		legacy := &v1alpha2.InferenceObjective{}
		if err := c.Get(ctx, req, legacy); err != nil {
			if !errors.IsNotFound(err) {
				return fmt.Errorf("unable to get InferenceObjective - %w", err)
			}
		} else if legacy.DeletionTimestamp.IsZero() {
			candidates = append(candidates, apixv1.ConvertFromV1Alpha2(legacy))
		}
	}

	if len(candidates) == 0 {
		// InferenceObjective object got deleted.
		c.Datastore.ObjectiveDelete(req)
		c.syncPriorityBands()
		return nil
	}

	var poolLabels map[string]string
	for _, candidate := range candidates {
		if candidate.Spec.PoolSelector != nil {
			var err error
			poolLabels, _, err = c.ownPoolLabels(ctx)
			if err != nil {
				return err
			}
			break
		}
	}
	for _, current := range candidates {
		if !MatchesPool(current.Spec, c.PoolGKNN, poolLabels) {
			continue
		}
		// Add or update the stored objective.
		logger = logger.WithValues("poolRefs", current.Spec.PoolRefs, "poolSelector", current.Spec.PoolSelector)
		if current.Spec.Priority == nil {
			// The API defines an unset priority as 0.
			current.Spec.Priority = ptr.To(int32(0))
		}
		c.Datastore.ObjectiveSet(current)
		c.syncPriorityBands()
		logger.Info("Added/Updated InferenceObjective")
		return nil
	}

	// No served version targets this inferencePool.
	logger.V(logutil.DEBUG).Info("Ignoring InferenceObjective without pool match",
		"candidates", len(candidates),
		"poolRefs", candidates[0].Spec.PoolRefs,
		"poolSelector", candidates[0].Spec.PoolSelector)
	c.Datastore.ObjectiveDelete(req)
	c.syncPriorityBands()
	return nil
}

func (c *Objective) syncPriorityBands() {
	if c.PriorityBandControlPlane == nil {
		return
	}
	desired := make(map[int]struct{})
	for _, objective := range c.Datastore.ObjectiveGetAll() {
		if objective.Spec.Priority != nil {
			desired[int(*objective.Spec.Priority)] = struct{}{}
		}
	}
	c.PriorityBandControlPlane.SubmitDesiredPriorities(desired)
}

// MatchesPoolRefs reports whether any list entry targets the pool. An empty
// entry kind falls back to the CRD default so undefaulted objects still
// match.
func MatchesPoolRefs(spec apixv1.InferenceObjectiveSpec, pool common.GKNN) bool {
	for _, ref := range spec.PoolRefs {
		if string(ref.Name) == pool.Name && string(ref.Group) == pool.Group &&
			string(cmp.Or(ref.Kind, "InferencePool")) == pool.Kind {
			return true
		}
	}
	return false
}

// matchesPool reports whether the spec targets the pool by list entry or
// selector. A nil poolLabels means the pool is missing and selector
// matching fails closed. An empty selector is rejected at admission by the
// poolSelector validation rule and is not re-checked here.
func MatchesPool(spec apixv1.InferenceObjectiveSpec, pool common.GKNN, poolLabels map[string]string) bool {
	if MatchesPoolRefs(spec, pool) {
		return true
	}
	if spec.PoolSelector == nil || poolLabels == nil {
		return false
	}
	sel, err := metav1.LabelSelectorAsSelector(spec.PoolSelector)
	if err != nil {
		return false
	}
	return sel.Matches(labels.Set(poolLabels))
}

// ownPoolLabels returns the labels of this controller's pool and whether
// the pool exists. A missing pool yields nil labels so selector matching
// fails closed; other errors propagate for requeue.
func (c *Objective) ownPoolLabels(ctx context.Context) (map[string]string, bool, error) {
	pool := &v1.InferencePool{}
	if err := c.Get(ctx, types.NamespacedName{Name: c.PoolGKNN.Name, Namespace: c.PoolGKNN.Namespace}, pool); err != nil {
		if errors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("unable to get InferencePool - %w", err)
	}
	if pool.Labels == nil {
		return map[string]string{}, true, nil
	}
	return pool.Labels, true, nil
}

// objectivesForPool lists namespaced v1 objectives targeting this pool by
// selector or list entry, for re-reconciliation when the pool is created or
// its labels change.
func (c *Objective) ObjectivesForPool(ctx context.Context) []types.NamespacedName {
	var reqs []types.NamespacedName
	list := &apixv1.InferenceObjectiveList{}
	if err := c.List(ctx, list, c.PoolGKNN.Namespace); err != nil {
		log.FromContext(ctx).Error(err, "Unable to list v1 InferenceObjectives for pool requeue")
		return nil
	}
	for _, obj := range list.Items {
		if obj.Spec.PoolSelector != nil || MatchesPoolRefs(obj.Spec, c.PoolGKNN) {
			reqs = append(reqs, types.NamespacedName{Name: obj.Name, Namespace: obj.Namespace})
		}
	}
	return reqs
}
