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

package server

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/llm-d/llm-d-router/pkg/epp/server/options"
)

// The options themselves live in package options, which the simulator-hosted router imports
// without the Kubernetes machinery this package carries. The names below keep every existing
// caller of server.Options unchanged.
type Options = options.Options

const (
	DefaultGrpcPort           = options.DefaultGrpcPort
	DefaultPoolNamespace      = options.DefaultPoolNamespace
	DefaultDrainTimeout       = options.DefaultDrainTimeout
	DefaultLeaseDuration      = options.DefaultLeaseDuration
	DefaultRenewDeadline      = options.DefaultRenewDeadline
	DefaultRetryPeriod        = options.DefaultRetryPeriod
	MinRefreshMetricsInterval = options.MinRefreshMetricsInterval

	HAPopulateNonLeaderDatastoreFeatureGate = options.HAPopulateNonLeaderDatastoreFeatureGate
)

// NewOptions returns the default options.
func NewOptions() *Options { return options.NewOptions() }

// IsDeprecatedMetricFlag reports whether name is a deprecated metric flag.
func IsDeprecatedMetricFlag(name string) bool { return options.IsDeprecatedMetricFlag(name) }

var (
	errReadMetricsClientCA = errors.New("reading metrics client CA")
	errNoValidMetricsCA    = errors.New("no valid CA certs in metrics client CA file")
)

// ConfigureMetricsTLS enables TLS, and optional client mTLS, on the metrics server.
func ConfigureMetricsTLS(opts *Options, mo *metricsserver.Options) error {
	if opts.MetricsCertDir == "" && opts.MetricsClientCAFile == "" {
		return nil
	}
	mo.SecureServing = true
	if opts.MetricsCertDir != "" {
		mo.CertDir = opts.MetricsCertDir
	}
	var clientCAs *x509.CertPool
	if opts.MetricsClientCAFile != "" {
		caPEM, err := os.ReadFile(opts.MetricsClientCAFile)
		if err != nil {
			return fmt.Errorf("%w %s: %v", errReadMetricsClientCA, opts.MetricsClientCAFile, err)
		}
		clientCAs = x509.NewCertPool()
		if !clientCAs.AppendCertsFromPEM(caPEM) {
			return fmt.Errorf("%w: %s", errNoValidMetricsCA, opts.MetricsClientCAFile)
		}
	}
	mo.TLSOpts = append(mo.TLSOpts, func(c *tls.Config) {
		c.MinVersion = tls.VersionTLS12
		if clientCAs != nil {
			c.ClientCAs = clientCAs
			c.ClientAuth = tls.RequireAndVerifyClientCert
		}
	})
	return nil
}

// LeaderElectionOverride returns a controller manager option override that applies the lease
// name and timings. It is a no-op on the manager options when leader election is disabled.
func LeaderElectionOverride(opts *Options) func(*ctrl.Options) {
	return func(o *ctrl.Options) {
		if !o.LeaderElection {
			return
		}
		if opts.LeaseName != "" {
			o.LeaderElectionID = opts.LeaseName
		}
		leaseDuration, renewDeadline, retryPeriod := opts.LeaseDuration, opts.RenewDeadline, opts.RetryPeriod
		o.LeaseDuration, o.RenewDeadline, o.RetryPeriod = &leaseDuration, &renewDeadline, &retryPeriod
	}
}
