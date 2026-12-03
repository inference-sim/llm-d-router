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

// Package legacy holds the five filters of the llm-d "default" router configuration (the GAIE decision tree) that the upstream deprecated
// and removed in kubernetes-sigs/gateway-api-inference-extension#1305 (commit ea23709b, 2025-08-05): low-queue-filter, least-queue-filter,
// least-kv-cache-filter, lora-affinity-filter and decision-tree-filter. The llm-d-benchmark precise-prefix sweeps measured a router that
// ran them, so a simulation of that setting needs them. Each decision rule is the removed code's, line for line; only the plugin
// interfaces, the metrics accessors and the source of randomness (the hosting runtime's) are this repository's.
package legacy
