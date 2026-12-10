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
	"errors"
	"testing"

	"crema/metric-provider/internal/scaling"

	"github.com/go-logr/logr"
)

type mockMetricWriter struct {
	calls int
}

func (m *mockMetricWriter) WriteMetricIgnoreFailure(ctx context.Context, metricName string, value float64, metricLabels map[string]string) error {
	m.calls++
	return nil
}

func floatPtr(v float64) *float64 { return &v }

func defaultAdvanced() *scaling.Advanced {
	return &scaling.Advanced{
		ScalerConfig: &scaling.ScalerConfig{
			MinInstances: 0,
			MaxInstances: 100,
			Behavior: &scaling.Behavior{
				ScaleUp:   &scaling.ScalingRules{StabilizationWindowSeconds: 0},
				ScaleDown: &scaling.ScalingRules{StabilizationWindowSeconds: 0},
			},
		},
	}
}

func TestScaler(t *testing.T) {
	ctx := context.Background()
	logger := logr.Discard()

	const (
		serviceName            = "test-service"
		workerpoolName         = "test-workerpool"
		projectID              = "test-project"
		location               = "test-location"
		serviceWorkloadName    = "projects/test-project/locations/test-location/services/test-service"
		workerpoolWorkloadName = "projects/test-project/locations/test-location/workerpools/test-workerpool"
	)

	manualScalingConfig := StaticConfig{UseMinInstances: false, OutputScalerMetrics: false}
	autoScalingConfig := StaticConfig{UseMinInstances: true, OutputScalerMetrics: false}

	t.Run("scale_minInstancesForWorkerPool_returnsError", func(t *testing.T) {
		s := NewScaler(&mockCloudRunClient{}, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
			},
		}
		if _, err := s.Scale(ctx, som); err == nil {
			t.Errorf("expected error for USE_MIN_INSTANCES with worker pool")
		}
	})

	t.Run("scale_getServiceInstanceCountError_doesNotUpdateInstances", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 0, errors.New("test exception")
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
			},
		}
		if _, err := s.Scale(ctx, som); err == nil {
			t.Errorf("expected error when GetServiceInstanceCount fails")
		}
		if len(crClient.updateServiceManualInstancesCalls) != 0 || len(crClient.updateServiceMinInstancesCalls) != 0 {
			t.Errorf("expected no update calls")
		}
	})

	t.Run("scale_getWorkerPoolInstanceCountError_doesNotUpdateInstances", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getWorkerPoolInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 0, errors.New("test exception")
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
			},
		}
		if _, err := s.Scale(ctx, som); err == nil {
			t.Errorf("expected error when GetWorkerPoolInstanceCount fails")
		}
		if len(crClient.updateWorkerPoolManualInstancesCalls) != 0 {
			t.Errorf("expected no update calls")
		}
	})

	t.Run("scale_noMetrics_scalesDownToZero", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 1 || crClient.updateServiceManualInstancesCalls[0].instances != 0 {
			t.Errorf("expected UpdateServiceManualInstances to 0, got %+v", crClient.updateServiceManualInstancesCalls)
		}
	})

	t.Run("scale_toIncreaseInstances_updatesServiceManualInstanceCount", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 1 || crClient.updateServiceManualInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateServiceManualInstances to 10, got %+v", crClient.updateServiceManualInstancesCalls)
		}
	})

	t.Run("scale_toIncreaseInstances_updatesWorkerPoolManualInstanceCount", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getWorkerPoolInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateWorkerPoolManualInstancesCalls) != 1 || crClient.updateWorkerPoolManualInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateWorkerPoolManualInstances to 10, got %+v", crClient.updateWorkerPoolManualInstancesCalls)
		}
	})

	t.Run("scale_toIncreaseInstances_updatesServiceMinInstanceCount", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceMinInstancesCalls) != 1 || crClient.updateServiceMinInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateServiceMinInstances to 10, got %+v", crClient.updateServiceMinInstancesCalls)
		}
	})

	t.Run("scale_withOutputMetricsEnabled_outputsMetrics", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		mw := &mockMetricWriter{}
		s := NewScaler(crClient, mw, StaticConfig{UseMinInstances: false, OutputScalerMetrics: true}, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		_, err := s.Scale(ctx, som)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mw.calls != 4 {
			t.Errorf("got %d metric calls, want 4", mw.calls)
		}
	})

	t.Run("scale_usesTargetAverageValue_whenTargetValueIsZero", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 1, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 200.0, TargetValue: floatPtr(0), TargetAverageValue: floatPtr(100.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceMinInstancesCalls) != 1 || crClient.updateServiceMinInstancesCalls[0].instances != 2 {
			t.Errorf("expected UpdateServiceMinInstances to 2, got %+v", crClient.updateServiceMinInstancesCalls)
		}
	})

	t.Run("scale_usesTargetAverageValue_whenBothAreSet", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 1, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 200.0, TargetValue: floatPtr(50.0), TargetAverageValue: floatPtr(100.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceMinInstancesCalls) != 1 || crClient.updateServiceMinInstancesCalls[0].instances != 2 {
			t.Errorf("expected UpdateServiceMinInstances to 2, got %+v", crClient.updateServiceMinInstancesCalls)
		}
	})

	t.Run("scale_skipsMetric_whenBothTargetsAreZero", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 1, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
			},
			Metrics: []*scaling.Metric{{Value: 200.0, TargetValue: floatPtr(0), TargetAverageValue: floatPtr(0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if status != scaling.ScalingStatusFailed {
			t.Errorf("got status %v, want %v", status, scaling.ScalingStatusFailed)
		}
		if len(crClient.updateServiceMinInstancesCalls) != 0 {
			t.Errorf("expected no update calls")
		}
	})

	t.Run("scale_newInstanceCountMatchesCurrent_doesNotUpdateInstances", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 1000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 0 || len(crClient.updateServiceMinInstancesCalls) != 0 || len(crClient.updateWorkerPoolManualInstancesCalls) != 0 {
			t.Errorf("expected no update calls")
		}
	})

	t.Run("scale_activeWithZeroMetric_boundsRecommendationToOne", func(t *testing.T) {
		testCases := []struct {
			name                 string
			currentInstanceCount int
			isActive             bool
			wantUpdates          []int
		}{
			{name: "active at one instance stays at one", currentInstanceCount: 1, isActive: true, wantUpdates: nil},
			{name: "active at three instances scales down to one", currentInstanceCount: 3, isActive: true, wantUpdates: []int{1}},
			{name: "active at zero instances scales up to one", currentInstanceCount: 0, isActive: true, wantUpdates: []int{1}},
			{name: "inactive at one instance scales down to zero", currentInstanceCount: 1, isActive: false, wantUpdates: []int{0}},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				crClient := &mockCloudRunClient{
					getWorkerPoolInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
						return tc.currentInstanceCount, nil
					},
				}
				s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
				som := &scaling.ScaledObjectMetrics{
					ScaledObject: &scaling.ScaledObject{
						ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
						Advanced:       defaultAdvanced(),
					},
					Metrics:  []*scaling.Metric{{Value: 0, TargetAverageValue: floatPtr(5.0)}},
					IsActive: tc.isActive,
				}

				status, err := s.Scale(ctx, som)
				if err != nil || status != scaling.ScalingStatusSucceeded {
					t.Fatalf("unexpected status=%v, err=%v", status, err)
				}

				var gotUpdates []int
				for _, call := range crClient.updateWorkerPoolManualInstancesCalls {
					gotUpdates = append(gotUpdates, call.instances)
				}

				if len(gotUpdates) != len(tc.wantUpdates) || (len(gotUpdates) == 1 && gotUpdates[0] != tc.wantUpdates[0]) {
					t.Errorf("expected UpdateWorkerPoolManualInstances calls %v, got %v", tc.wantUpdates, gotUpdates)
				}
			})
		}
	})

	t.Run("scale_activeWithZeroMetric_respectsMaxInstancesOfZero", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getWorkerPoolInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 0, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
				Advanced: &scaling.Advanced{
					ScalerConfig: &scaling.ScalerConfig{MinInstances: 0, MaxInstances: 0},
				},
			},
			Metrics:  []*scaling.Metric{{Value: 0, TargetAverageValue: floatPtr(5.0)}},
			IsActive: true,
		}

		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}

		if len(crClient.updateWorkerPoolManualInstancesCalls) != 0 {
			t.Errorf("expected no update calls, got %+v", crClient.updateWorkerPoolManualInstancesCalls)
		}
	})

	t.Run("scale_appliesMaxInstances", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 1, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, autoScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced: &scaling.Advanced{
					ScalerConfig: &scaling.ScalerConfig{
						MinInstances: 5,
						MaxInstances: 10,
						Behavior: &scaling.Behavior{
							ScaleUp:   &scaling.ScalingRules{StabilizationWindowSeconds: 0},
							ScaleDown: &scaling.ScalingRules{StabilizationWindowSeconds: 0},
						},
					},
				},
			},
			Metrics: []*scaling.Metric{{Value: 3000.0, TargetValue: floatPtr(200.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceMinInstancesCalls) != 1 || crClient.updateServiceMinInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateServiceMinInstances to 10, got %+v", crClient.updateServiceMinInstancesCalls)
		}
	})

	t.Run("scale_withServiceApiException_returnsError", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
			updateServiceManualInstancesFunc: func(ctx context.Context, serviceName string, instances int, projectID, region string) error {
				return errors.New("api exception")
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		if _, err := s.Scale(ctx, som); err == nil {
			t.Errorf("expected error when UpdateServiceManualInstances fails")
		}
	})

	t.Run("scale_minInstancesGreaterThanMaxInstances_returnsError", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				return 5, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced: &scaling.Advanced{
					ScalerConfig: &scaling.ScalerConfig{
						MinInstances: 20,
						MaxInstances: 10,
					},
				},
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err == nil || status != scaling.ScalingStatusFailed {
			t.Errorf("expected error and ScalingStatusFailed when minInstances > maxInstances, got status=%v, err=%v", status, err)
		}
	})

	t.Run("scale_setsScalerTypesAnnotationOnService_whenInstanceCountUnchanged", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, map[string]string{"owner/team": "payments"}, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"kafka"},
			},
			Metrics: []*scaling.Metric{{Value: 1000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 0 {
			t.Errorf("expected no instance update calls, got %+v", crClient.updateServiceManualInstancesCalls)
		}
		if len(crClient.updateServiceAnnotationCalls) != 1 {
			t.Fatalf("expected 1 annotation update call, got %d", len(crClient.updateServiceAnnotationCalls))
		}
		call := crClient.updateServiceAnnotationCalls[0]
		if call.name != serviceName || call.key != ScalerTypesAnnotationKey || call.value != "kafka" || call.projectID != projectID || call.region != location {
			t.Errorf("unexpected annotation update call: %+v", call)
		}
	})

	t.Run("scale_setsScalerTypesAnnotationOnWorkerPool_deduplicatedAndSorted", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getWorkerPoolStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, nil, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: workerpoolWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"kafka", "gcp-pubsub", "kafka"},
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateWorkerPoolManualInstancesCalls) != 1 || crClient.updateWorkerPoolManualInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateWorkerPoolManualInstances to 10, got %+v", crClient.updateWorkerPoolManualInstancesCalls)
		}
		if len(crClient.updateWorkerPoolAnnotationCalls) != 1 {
			t.Fatalf("expected 1 annotation update call, got %d", len(crClient.updateWorkerPoolAnnotationCalls))
		}
		call := crClient.updateWorkerPoolAnnotationCalls[0]
		if call.name != workerpoolName || call.key != ScalerTypesAnnotationKey || call.value != "gcp-pubsub,kafka" {
			t.Errorf("unexpected annotation update call: %+v", call)
		}
	})

	t.Run("scale_updatesScalerTypesAnnotation_whenDrifted", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, map[string]string{ScalerTypesAnnotationKey: "kafka"}, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"gcp-pubsub", "kafka"},
			},
			Metrics: []*scaling.Metric{{Value: 1000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceAnnotationCalls) != 1 || crClient.updateServiceAnnotationCalls[0].value != "gcp-pubsub,kafka" {
			t.Errorf("expected annotation update to gcp-pubsub,kafka, got %+v", crClient.updateServiceAnnotationCalls)
		}
	})

	t.Run("scale_skipsScalerTypesAnnotationUpdate_whenAlreadyMatches", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, map[string]string{ScalerTypesAnnotationKey: "gcp-pubsub,kafka"}, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"gcp-pubsub", "kafka"},
			},
			Metrics: []*scaling.Metric{{Value: 1000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceAnnotationCalls) != 0 {
			t.Errorf("expected 0 annotation update calls, got %+v", crClient.updateServiceAnnotationCalls)
		}
	})

	t.Run("scale_annotationUpdateFailure_doesNotFailScaling", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, nil, nil
			},
			updateServiceAnnotationFunc: func(ctx context.Context, serviceName, key, value, projectID, region string) error {
				return errors.New("annotation update rejected")
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"kafka"},
			},
			Metrics: []*scaling.Metric{{Value: 2000.0, TargetValue: floatPtr(1000.0)}},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("expected scaling to succeed despite annotation error, got status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 1 || crClient.updateServiceManualInstancesCalls[0].instances != 10 {
			t.Errorf("expected UpdateServiceManualInstances to 10, got %+v", crClient.updateServiceManualInstancesCalls)
		}
		if len(crClient.updateServiceAnnotationCalls) != 1 {
			t.Errorf("expected 1 annotation update attempt, got %d", len(crClient.updateServiceAnnotationCalls))
		}
	})

	t.Run("scale_noMetrics_stillSyncsScalerTypesAnnotation", func(t *testing.T) {
		crClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				return 5, nil, nil
			},
		}
		s := NewScaler(crClient, &mockMetricWriter{}, manualScalingConfig, projectID, logger)
		som := &scaling.ScaledObjectMetrics{
			ScaledObject: &scaling.ScaledObject{
				ScaleTargetRef: &scaling.ScaleTargetRef{Name: serviceWorkloadName},
				Advanced:       defaultAdvanced(),
				TriggerTypes:   []string{"kafka"},
			},
		}
		status, err := s.Scale(ctx, som)
		if err != nil || status != scaling.ScalingStatusSucceeded {
			t.Fatalf("unexpected status=%v, err=%v", status, err)
		}
		if len(crClient.updateServiceManualInstancesCalls) != 1 || crClient.updateServiceManualInstancesCalls[0].instances != 0 {
			t.Errorf("expected UpdateServiceManualInstances to 0, got %+v", crClient.updateServiceManualInstancesCalls)
		}
		if len(crClient.updateServiceAnnotationCalls) != 1 || crClient.updateServiceAnnotationCalls[0].value != "kafka" {
			t.Errorf("expected annotation update to kafka, got %+v", crClient.updateServiceAnnotationCalls)
		}
	})
}
