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
	"testing"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
)

func TestLeaderElectionOverride(t *testing.T) {
	opts := NewOptions()
	opts.LeaseName = "epp-replacement"
	opts.LeaseDuration, opts.RenewDeadline, opts.RetryPeriod = 40*time.Second, 30*time.Second, 3*time.Second

	enabled := ctrl.Options{LeaderElection: true, LeaderElectionID: "epp-ns-pool.llm-d.ai"}
	LeaderElectionOverride(opts)(&enabled)
	if enabled.LeaderElectionID != "epp-replacement" {
		t.Errorf("LeaderElectionID = %q, want %q", enabled.LeaderElectionID, "epp-replacement")
	}
	if enabled.LeaseDuration == nil || *enabled.LeaseDuration != 40*time.Second ||
		enabled.RenewDeadline == nil || *enabled.RenewDeadline != 30*time.Second ||
		enabled.RetryPeriod == nil || *enabled.RetryPeriod != 3*time.Second {
		t.Errorf("lease timings not applied: %v %v %v", enabled.LeaseDuration, enabled.RenewDeadline, enabled.RetryPeriod)
	}

	opts.LeaseName = ""
	derived := ctrl.Options{LeaderElection: true, LeaderElectionID: "epp-ns-pool.llm-d.ai"}
	LeaderElectionOverride(opts)(&derived)
	if derived.LeaderElectionID != "epp-ns-pool.llm-d.ai" {
		t.Errorf("empty lease name changed LeaderElectionID to %q", derived.LeaderElectionID)
	}

	disabled := ctrl.Options{}
	LeaderElectionOverride(opts)(&disabled)
	if disabled.LeaseDuration != nil || disabled.LeaderElectionID != "" {
		t.Errorf("override changed manager options with leader election disabled: %+v", disabled)
	}
}
