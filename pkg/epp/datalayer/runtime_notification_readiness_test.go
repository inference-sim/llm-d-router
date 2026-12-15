/*
Copyright 2025 The Kubernetes Authors.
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
	"strings"
	"testing"
	"time"
)

type fakeSync struct {
	name   string
	synced bool
}

func (f *fakeSync) Name() string    { return f.name }
func (f *fakeSync) HasSynced() bool { return f.synced }

func TestRuntimeNotificationReadiness(t *testing.T) {
	runtime := NewRuntime(time.Second)
	if err := runtime.CheckReady(); err == nil {
		t.Fatal("CheckReady() before Start returned nil")
	}

	if err := runtime.Start(context.Background(), nil); err != nil {
		t.Fatalf("Start() without notification sources: %v", err)
	}
	if err := runtime.CheckReady(); err != nil {
		t.Fatalf("CheckReady() without notification sources: %v", err)
	}

	initialSync := &fakeSync{name: "pods"}
	runtime.notificationSyncs = []InitialSync{initialSync}
	if err := runtime.CheckReady(); err == nil || !strings.Contains(err.Error(), "pods") {
		t.Fatalf("CheckReady() error = %v, want pending source name", err)
	}

	initialSync.synced = true
	if err := runtime.CheckReady(); err != nil {
		t.Fatalf("CheckReady() after an empty initial list: %v", err)
	}
}
