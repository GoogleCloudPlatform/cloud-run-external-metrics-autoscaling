// Copyright 2025 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package scaler

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"crema/metric-provider/internal/scaling"

	"github.com/go-logr/logr"
)

const (
	// ScalerTypesAnnotationKey is the Cloud Run annotation key recording configured CREMA scaler types.
	ScalerTypesAnnotationKey = "crema/scaler-types"

	recommendedInstanceCountMetricName = "recommended_instance_count"
	requestedInstanceCountMetricName   = "requested_instance_count"
	metricValueMetricName              = "metric_value"
	targetValueMetricName              = "target_value"
	targetAverageValueMetricName       = "target_average_value"
)

// MetricWriter defines the interface for writing custom metrics.
type MetricWriter interface {
	WriteMetricIgnoreFailure(ctx context.Context, metricName string, value float64, metricLabels map[string]string) error
}

// Scaler performs scaling logic for a single ScaledObject.
type Scaler struct {
	mu                 sync.Mutex
	scalingStabilizers map[string]*ScalingStabilizer
	cloudRunClient     CloudRunClient
	metricsService     MetricWriter
	staticConfig       StaticConfig
	projectID          string
	logger             logr.Logger
}

// NewScaler creates a new Scaler for a ScaledObject.
func NewScaler(
	cloudRunClient CloudRunClient,
	metricsService MetricWriter,
	config StaticConfig,
	projectID string,
	logger logr.Logger,
) *Scaler {
	return &Scaler{
		scalingStabilizers: make(map[string]*ScalingStabilizer),
		cloudRunClient:     cloudRunClient,
		metricsService:     metricsService,
		staticConfig:       config,
		projectID:          projectID,
		logger:             logger,
	}
}

// Scale scales the target Cloud Run service or worker pool based on the provided metrics.
func (s *Scaler) Scale(ctx context.Context, scaledObjectMetrics *scaling.ScaledObjectMetrics) (scaling.ScalingStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	var workloadName string
	if scaledObjectMetrics != nil && scaledObjectMetrics.ScaledObject != nil && scaledObjectMetrics.ScaledObject.ScaleTargetRef != nil {
		workloadName = scaledObjectMetrics.ScaledObject.ScaleTargetRef.Name
	}
	workloadInfo, err := ParseWorkloadInfo(workloadName)
	if err != nil {
		return scaling.ScalingStatusFailed, err
	}

	if workloadInfo.WorkloadType == WorkloadTypeWorkerPool && s.staticConfig.UseMinInstances {
		return scaling.ScalingStatusFailed, fmt.Errorf("USE_MIN_INSTANCES is not supported for worker pool workloads")
	}

	workloadState, err := GetWorkloadState(ctx, s.cloudRunClient, workloadInfo)
	if err != nil {
		return scaling.ScalingStatusFailed, err
	}
	currentInstanceCount := workloadState.InstanceCount
	s.logger.Info(
		fmt.Sprintf("Current instances for %s: %d", workloadName, currentInstanceCount),
		"resource", workloadName,
		"currentInstanceCount", currentInstanceCount,
	)

	unboundedRecommendation := 0
	hasValidTrigger := false

	if len(scaledObjectMetrics.Metrics) == 0 {
		s.logger.Info(
			fmt.Sprintf("No metrics configured for %s, scaling down to 0", workloadName),
			"resource", workloadName,
		)
		if err := s.updateInstanceCount(ctx, 0, workloadInfo); err != nil {
			return scaling.ScalingStatusFailed, err
		}
		s.syncScalerTypesAnnotation(ctx, workloadInfo, workloadName, workloadState.Annotations, scaledObjectMetrics.ScaledObject)
		return scaling.ScalingStatusSucceeded, nil
	}

	for _, metric := range scaledObjectMetrics.Metrics {
		var recommendation int
		if metric.HasTargetAverageValue() && metric.GetTargetAverageValue() > 0 {
			recommendation = MakeTargetAverageValueRecommendation(metric.Value, metric.GetTargetAverageValue(), currentInstanceCount)
		} else if metric.HasTargetValue() && metric.GetTargetValue() > 0 {
			recommendation = MakeTargetValueRecommendation(metric.Value, metric.GetTargetValue(), currentInstanceCount)
		} else {
			s.logger.Info(
				fmt.Sprintf("Target value and target average value for %s are 0. At least one must be a non-zero value. Skipping scaling workload %s on the trigger.", metric.TriggerID, workloadName),
			)
			continue
		}
		s.logger.Info(
			fmt.Sprintf("Recommendation for %s based on scaling trigger %s: %d", workloadName, metric.TriggerID, recommendation),
		)

		if s.staticConfig.OutputScalerMetrics {
			s.emitTriggerMetrics(ctx, metric, workloadInfo)
		}

		unboundedRecommendation = max(unboundedRecommendation, recommendation)
		hasValidTrigger = true
	}

	if !hasValidTrigger {
		s.logger.Info(
			fmt.Sprintf("No valid triggers found for %s. Skipping scaling workload.", workloadName),
		)
		return scaling.ScalingStatusFailed, nil
	}

	// An active scaler needs at least one instance even when its metric recommends 0, e.g. a
	// Temporal task queue with no backlog whose workflows are still running.
	if scaledObjectMetrics.IsActive && unboundedRecommendation < 1 {
		s.logger.Info(
			fmt.Sprintf("A scaler for %s is active. Raising the recommendation from %d to 1.", workloadName, unboundedRecommendation),
			"resource", workloadName,
		)
		unboundedRecommendation = 1
	}

	var scalerConfig *scaling.ScalerConfig
	if scaledObjectMetrics.ScaledObject != nil && scaledObjectMetrics.ScaledObject.Advanced != nil {
		scalerConfig = scaledObjectMetrics.ScaledObject.Advanced.ScalerConfig
	}

	scalingStabilizer, ok := s.scalingStabilizers[workloadInfo.Name]
	if !ok {
		scalingStabilizer = NewScalingStabilizer(currentInstanceCount, s.logger)
		s.scalingStabilizers[workloadInfo.Name] = scalingStabilizer
	}

	newInstanceCount, err := s.getBoundedRecommendation(
		currentInstanceCount,
		unboundedRecommendation,
		scalingStabilizer,
		scalerConfig,
		now,
		workloadName,
	)
	if err != nil {
		return scaling.ScalingStatusFailed, err
	}

	s.logger.Info(
		fmt.Sprintf("Recommended instances for %s: %d", workloadName, newInstanceCount),
		"resource", workloadName,
		"recommendedInstanceCount", newInstanceCount,
	)
	if newInstanceCount != currentInstanceCount {
		if err := s.updateInstanceCount(ctx, newInstanceCount, workloadInfo); err != nil {
			return scaling.ScalingStatusFailed, err
		}
		scalingStabilizer.MarkScaleEvent(scalerConfig.GetBehavior(), now, currentInstanceCount, newInstanceCount)
	} else {
		s.logger.Info(
			fmt.Sprintf("Recommended instances for %s is unchanged.", workloadName),
			"resource", workloadName,
		)
	}

	s.syncScalerTypesAnnotation(ctx, workloadInfo, workloadName, workloadState.Annotations, scaledObjectMetrics.ScaledObject)

	if s.staticConfig.OutputScalerMetrics {
		s.emitInstanceCountMetrics(ctx, unboundedRecommendation, newInstanceCount, workloadInfo)
	}

	return scaling.ScalingStatusSucceeded, nil
}

func (s *Scaler) getBoundedRecommendation(
	currentInstanceCount int,
	unboundedRecommendation int,
	scalingStabilizer *ScalingStabilizer,
	scalerConfig *scaling.ScalerConfig,
	now time.Time,
	workloadName string,
) (int, error) {
	stabilizedInstanceCount := scalingStabilizer.GetStabilizedRecommendation(
		scalerConfig.GetBehavior(),
		now,
		currentInstanceCount,
		unboundedRecommendation,
		workloadName,
	)

	minInst := int(scalerConfig.GetMinInstances())
	maxInst := int(scalerConfig.GetMaxInstances())
	if minInst > maxInst {
		return 0, fmt.Errorf("minInstances (%d) cannot be greater than maxInstances (%d)", minInst, maxInst)
	}
	newInstanceCount := min(max(stabilizedInstanceCount, minInst), maxInst)

	if newInstanceCount != stabilizedInstanceCount {
		s.logger.Info(
			fmt.Sprintf("Recommendation for %s was clamped to range", workloadName),
			"resource", workloadName,
			"minReplicaCount", minInst,
			"maxReplicaCount", maxInst,
		)
	}

	return newInstanceCount, nil
}

func (s *Scaler) updateInstanceCount(ctx context.Context, newInstanceCount int, workloadInfo WorkloadInfo) error {
	if s.staticConfig.UseMinInstances {
		if workloadInfo.WorkloadType == WorkloadTypeService {
			if err := s.cloudRunClient.UpdateServiceMinInstances(ctx, workloadInfo.Name, newInstanceCount, workloadInfo.ProjectID, workloadInfo.Location); err != nil {
				s.logger.Error(err, fmt.Sprintf("Failed to update min instances for %s", workloadInfo.Name))
				return err
			}
			return nil
		}
		return fmt.Errorf("min instances are not supported for worker pools")
	}

	if workloadInfo.WorkloadType == WorkloadTypeService {
		if err := s.cloudRunClient.UpdateServiceManualInstances(ctx, workloadInfo.Name, newInstanceCount, workloadInfo.ProjectID, workloadInfo.Location); err != nil {
			return err
		}
		s.logger.Info(fmt.Sprintf("Sent update request for service %s to set instances to %d.", workloadInfo.Name, newInstanceCount))
		return nil
	}

	if err := s.cloudRunClient.UpdateWorkerPoolManualInstances(ctx, workloadInfo.Name, newInstanceCount, workloadInfo.ProjectID, workloadInfo.Location); err != nil {
		return err
	}
	s.logger.Info(fmt.Sprintf("Sent update request for workerpool %s to set instances to %d.", workloadInfo.Name, newInstanceCount))
	return nil
}

func (s *Scaler) emitInstanceCountMetrics(ctx context.Context, recommendedInstanceCount, newInstanceCount int, workloadInfo WorkloadInfo) {
	metricLabels := map[string]string{
		"project_id":       s.projectID,
		"consumer_service": workloadInfo.Name,
	}
	if err := s.metricsService.WriteMetricIgnoreFailure(ctx, recommendedInstanceCountMetricName, float64(recommendedInstanceCount), metricLabels); err != nil {
		s.logger.Error(err, "Failed to write metrics to Cloud Monitoring.")
		return
	}
	if err := s.metricsService.WriteMetricIgnoreFailure(ctx, requestedInstanceCountMetricName, float64(newInstanceCount), metricLabels); err != nil {
		s.logger.Error(err, "Failed to write metrics to Cloud Monitoring.")
	}
}

func (s *Scaler) emitTriggerMetrics(ctx context.Context, metric *scaling.Metric, workloadInfo WorkloadInfo) {
	metricLabels := map[string]string{
		"project_id":       s.projectID,
		"consumer_service": workloadInfo.Name,
		"trigger_id":       metric.TriggerID,
	}
	if err := s.metricsService.WriteMetricIgnoreFailure(ctx, metric.TriggerType+"/"+metricValueMetricName, metric.Value, metricLabels); err != nil {
		s.logger.Error(err, "Failed to write metrics to Cloud Monitoring.")
		return
	}
	if metric.HasTargetAverageValue() {
		if err := s.metricsService.WriteMetricIgnoreFailure(ctx, metric.TriggerType+"/"+targetAverageValueMetricName, metric.GetTargetAverageValue(), metricLabels); err != nil {
			s.logger.Error(err, "Failed to write metrics to Cloud Monitoring.")
		}
	} else {
		if err := s.metricsService.WriteMetricIgnoreFailure(ctx, metric.TriggerType+"/"+targetValueMetricName, metric.GetTargetValue(), metricLabels); err != nil {
			s.logger.Error(err, "Failed to write metrics to Cloud Monitoring.")
		}
	}
}

func (s *Scaler) syncScalerTypesAnnotation(
	ctx context.Context,
	workloadInfo WorkloadInfo,
	workloadName string,
	currentAnnotations map[string]string,
	scaledObject *scaling.ScaledObject,
) {
	desired := formatScalerTypes(scaledObject)
	if desired == "" {
		return
	}
	if existing, ok := currentAnnotations[ScalerTypesAnnotationKey]; ok && existing == desired {
		return
	}

	var err error
	if workloadInfo.WorkloadType == WorkloadTypeService {
		err = s.cloudRunClient.UpdateServiceAnnotation(
			ctx,
			workloadInfo.Name,
			ScalerTypesAnnotationKey,
			desired,
			workloadInfo.ProjectID,
			workloadInfo.Location,
		)
	} else {
		err = s.cloudRunClient.UpdateWorkerPoolAnnotation(
			ctx,
			workloadInfo.Name,
			ScalerTypesAnnotationKey,
			desired,
			workloadInfo.ProjectID,
			workloadInfo.Location,
		)
	}
	if err != nil {
		s.logger.Error(
			err,
			fmt.Sprintf("Failed to update %s annotation for %s", ScalerTypesAnnotationKey, workloadName),
			"resource", workloadName,
			"scalerTypes", desired,
		)
		return
	}
	s.logger.Info(
		fmt.Sprintf("Updated %s annotation for %s to %s", ScalerTypesAnnotationKey, workloadName, desired),
		"resource", workloadName,
		"scalerTypes", desired,
	)
}

func formatScalerTypes(scaledObject *scaling.ScaledObject) string {
	if scaledObject == nil || len(scaledObject.TriggerTypes) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(scaledObject.TriggerTypes))
	types := make([]string, 0, len(scaledObject.TriggerTypes))
	for _, raw := range scaledObject.TriggerTypes {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if _, exists := seen[t]; exists {
			continue
		}
		seen[t] = struct{}{}
		types = append(types, t)
	}
	if len(types) == 0 {
		return ""
	}
	sort.Strings(types)
	return strings.Join(types, ",")
}
