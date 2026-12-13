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

package hosting

import (
	"context"
	"fmt"
	"net/http"
)

// Runtime is a Host that also gives named random streams and per-runtime state, and says whether a host drives the
// router's background work.
type Runtime interface {
	Host

	// Rand returns the named random stream.
	Rand(stream string) Rand

	// Local returns the value stored under key, storing init() first if there is none. It holds
	// state that is process-wide under RealRuntime and per-runtime under a hosted runtime.
	Local(key any, init func() any) any

	// Hosted reports whether a host drives the router's background work. When true, loops that
	// the router would run on their own goroutines are driven by the host instead.
	Hosted() bool
}

// Rand is a source of random numbers.
type Rand interface {
	Float64() float64
	IntN(n int) int
	Shuffle(n int, swap func(i, j int))
}

// RuntimeFrom returns the host carried by ctx as a Runtime, or RealRuntime if that host is not one.
func RuntimeFrom(ctx context.Context) Runtime {
	if rt, ok := From(ctx).(Runtime); ok {
		return rt
	}
	return RealRuntime
}

// RoundTripper is implemented by a Runtime that serves the router's outbound HTTP requests itself,
// for example a simulator that plays the model servers.
type RoundTripper interface {
	RoundTrip(*http.Request) (*http.Response, error)
}

// Transport returns base wrapped so that a request whose context carries a hosted Runtime that
// implements RoundTripper is served by that Runtime instead of the network.
func Transport(base http.RoundTripper) http.RoundTripper {
	return hostedTransport{base: base}
}

type hostedTransport struct{ base http.RoundTripper }

func (t hostedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if rt := RuntimeFrom(r.Context()); rt.Hosted() {
		if server, ok := rt.(RoundTripper); ok {
			return server.RoundTrip(r)
		}
		// A hosted router never reaches the network: its runtime owns time and outbound I/O.
		return nil, fmt.Errorf("hosting: the hosted runtime does not serve HTTP; refusing %s %s", r.Method, r.URL)
	}
	return t.base.RoundTrip(r)
}

// CloseIdleConnections forwards to the base transport, as http.Client.CloseIdleConnections expects.
func (t hostedTransport) CloseIdleConnections() {
	if c, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
