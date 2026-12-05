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

package datalayer

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/go-logr/logr"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/llm-d/llm-d-router/pkg/common/observability/logging"
	fwkdl "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/datalayer"
	"github.com/llm-d/llm-d-router/pkg/epp/metrics"
)

// NotifyHosted delivers a Kubernetes object notification that a host produced to the
// notification sources of the object's kind and to their extractors, by the path a watch takes
// (DispatchNotification).
//
// A router that runs in a process of its own binds each notification source to a
// controller-runtime watch in Start. An embedded router never calls Start, so nothing delivers
// those notifications; the embedding calls NotifyHosted for the objects it creates, updates and
// deletes. Sources are served in name order, so the order of delivery does not depend on map
// order. It returns the joined errors of the sources and extractors that failed.
func (r *Runtime) NotifyHosted(ctx context.Context, gvk schema.GroupVersionKind, event fwkdl.NotificationEvent) error {
	var names []string
	r.notification.Range(func(name string, src fwkdl.NotificationSource) bool {
		if src.GVK() == gvk {
			names = append(names, name)
		}
		return true
	})
	sort.Strings(names)
	var errs []error
	for _, name := range names {
		src, _ := r.notification.Get(name)
		var extractors []fwkdl.NotificationExtractor
		if raw, ok := r.extractors.Get(name); ok {
			for _, e := range raw {
				extractors = append(extractors, e.(fwkdl.NotificationExtractor))
			}
		}
		if err := DispatchNotification(ctx, r.logger, src, extractors, &event); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DispatchNotification delivers one notification event to its source and then to each of the
// source's extractors, recovering extractor panics. A Kubernetes watch (package k8sbind) and a
// host that produces the notifications itself (NotifyHosted) deliver through it.
func DispatchNotification(ctx context.Context, log logr.Logger, src fwkdl.NotificationSource, extractors []fwkdl.NotificationExtractor, event *fwkdl.NotificationEvent) error {
	log.V(logging.TRACE).Info("processing notification", "eventType", event.Type)

	processed, err := src.Notify(ctx, *event)
	if err != nil {
		log.Error(err, "notifier failed to process event")
		return err
	}
	if processed == nil {
		return nil
	}

	var extractErrors []error
	for _, ext := range extractors {
		if err := RunRecoveredExtractor(log, src.TypedName().Type, ext.TypedName().Type, func() error {
			return ext.Extract(ctx, *processed)
		}); err != nil {
			metrics.RecordDataLayerExtractError(src.TypedName().Type, ext.TypedName().Type)
			log.Error(err, "extractor failed", "extractor", ext.TypedName())
			extractErrors = append(extractErrors, fmt.Errorf("extractor %s failed: %w", ext.TypedName(), err))
		}
	}

	return errors.Join(extractErrors...)
}
