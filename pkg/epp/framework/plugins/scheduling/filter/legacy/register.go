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

package legacy

import "github.com/llm-d/llm-d-router/pkg/epp/framework/interface/plugin"

// Register registers the five filters. They are Beta: they were the stack's default scheduling, so a configuration that names them (the llm-d
// "default" one) runs without the experimental-plugins flag, as it did where it was measured. The decision tree declares the plugins it
// refers to so that the configuration loader instantiates them first.
func Register() {
	plugin.Register(LowQueueFilterType, plugin.StabilityBeta, LowQueueFilterFactory)
	plugin.Register(LeastQueueFilterType, plugin.StabilityBeta, LeastQueueFilterFactory)
	plugin.Register(LeastKVCacheFilterType, plugin.StabilityBeta, LeastKVCacheFilterFactory)
	plugin.Register(LoraAffinityFilterType, plugin.StabilityBeta, LoraAffinityFilterFactory)
	plugin.RegisterWithPluginDependencies(DecisionTreeFilterType, plugin.StabilityBeta, DecisionTreeFilterFactory, DecisionTreeConfigParser)
}
