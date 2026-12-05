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
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/llm-d/llm-d-router/apix/v1alpha2"
	"github.com/llm-d/llm-d-router/pkg/common"
	logutil "github.com/llm-d/llm-d-router/pkg/common/observability/logging"
	"github.com/llm-d/llm-d-router/pkg/epp/datastore"
)

// ModelRewrite reconciles InferenceModelRewrites into the datastore. The fields are those of
// controller.InferenceModelRewriteReconciler.
type ModelRewrite struct {
	Reader
	Datastore datastore.Datastore
	PoolGKNN  common.GKNN
}

func (c *ModelRewrite) Reconcile(ctx context.Context, req types.NamespacedName) error {
	logger := log.FromContext(ctx).V(logutil.DEFAULT)
	ctx = log.IntoContext(ctx, logger)

	logger.Info("Reconciling InferenceModelRewrite")

	infModelRewrite := &v1alpha2.InferenceModelRewrite{}
	notFound := false
	if err := c.Get(ctx, req, infModelRewrite); err != nil {
		if !errors.IsNotFound(err) {
			return fmt.Errorf("unable to get InferenceModelRewrite - %w", err)
		}
		notFound = true
	}

	isDeleted := !infModelRewrite.DeletionTimestamp.IsZero()
	isPooRefUnmatch := infModelRewrite.Spec.PoolRef == nil ||
		infModelRewrite.Spec.PoolRef.Name != v1alpha2.ObjectName(c.PoolGKNN.Name) ||
		infModelRewrite.Spec.PoolRef.Group != v1alpha2.Group(c.PoolGKNN.Group)

	if notFound || isDeleted || isPooRefUnmatch {
		// InferenceModelRewrite object got deleted or changed the referenced pool.
		c.Datastore.ModelRewriteDelete(req)
		return nil
	}

	// Add or update if the InferenceModelRewrite instance has a creation timestamp older than the existing entry of the model.
	logger = logger.WithValues("poolRef", infModelRewrite.Spec.PoolRef)
	c.Datastore.ModelRewriteSet(infModelRewrite)
	logger.Info("Added/Updated InferenceModelRewrite")

	return nil
}
