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
// Package registry is the Prometheus registry the router's metrics register on. A deployed router
// serves controller-runtime's registry, which every controller-runtime component also registers
// on; linking that registry pulls in the client-go leader-election and informer machinery. The
// router therefore registers here, and the deployed router, which links controller-runtime
// anyway, calls Redirect once at start-up so that these metrics appear on the registry it
// serves. A router hosted in a simulator never redirects, and its metrics stay on the process's
// default Prometheus registry, where any host reads them with prometheus.DefaultGatherer.
package registry

import (
	"errors"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// RegistererGatherer is a registry that can be registered on and gathered from.
type RegistererGatherer interface {
	prometheus.Registerer
	prometheus.Gatherer
}

// Registry is the router's registry.
var Registry = &delegating{local: prometheus.DefaultRegisterer, gather: prometheus.DefaultGatherer}

type delegating struct {
	mu     sync.Mutex
	local  prometheus.Registerer
	gather prometheus.Gatherer
	target RegistererGatherer
	held   []prometheus.Collector // registered here, replayed on Redirect
}

// Redirect makes target the registry: the collectors registered so far move onto it, and every
// later call goes to it. It is for the deployed router, once, before it starts serving.
func Redirect(target RegistererGatherer) {
	Registry.mu.Lock()
	defer Registry.mu.Unlock()
	if Registry.target != nil {
		return
	}
	for _, c := range Registry.held {
		Registry.local.Unregister(c)
		if err := target.Register(c); err != nil {
			var are prometheus.AlreadyRegisteredError
			if !errors.As(err, &are) {
				panic(err)
			}
		}
	}
	Registry.held = nil
	Registry.target = target
}

func (d *delegating) Register(c prometheus.Collector) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.target != nil {
		return d.target.Register(c)
	}
	if err := d.local.Register(c); err != nil {
		return err
	}
	d.held = append(d.held, c)
	return nil
}

func (d *delegating) MustRegister(cs ...prometheus.Collector) {
	for _, c := range cs {
		if err := d.Register(c); err != nil {
			panic(err)
		}
	}
}

func (d *delegating) Unregister(c prometheus.Collector) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.target != nil {
		return d.target.Unregister(c)
	}
	for i, h := range d.held {
		if h == c {
			d.held = append(d.held[:i], d.held[i+1:]...)
			break
		}
	}
	return d.local.Unregister(c)
}

func (d *delegating) Gather() ([]*dto.MetricFamily, error) {
	d.mu.Lock()
	t := d.target
	d.mu.Unlock()
	if t != nil {
		return t.Gather()
	}
	return d.gather.Gather()
}
