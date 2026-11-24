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
	"reflect"
	"sync"
	"testing"
)

type updateInstancesCall struct {
	name      string
	instances int
	projectID string
	region    string
}

type updateAnnotationCall struct {
	name      string
	key       string
	value     string
	projectID string
	region    string
}

type mockCloudRunClient struct {
	mu                                   sync.Mutex
	getServiceInstanceCountFunc          func(ctx context.Context, serviceName, projectID, region string) (int, error)
	getWorkerPoolInstanceCountFunc       func(ctx context.Context, workerpoolName, projectID, region string) (int, error)
	getServiceStateFunc                  func(ctx context.Context, serviceName, projectID, region string) (int, map[string]string, error)
	getWorkerPoolStateFunc               func(ctx context.Context, workerpoolName, projectID, region string) (int, map[string]string, error)
	updateServiceMinInstancesFunc        func(ctx context.Context, serviceName string, instances int, projectID, region string) error
	updateServiceManualInstancesFunc     func(ctx context.Context, serviceName string, instances int, projectID, region string) error
	updateWorkerPoolManualInstancesFunc  func(ctx context.Context, workerpoolName string, instances int, projectID, region string) error
	updateServiceAnnotationFunc          func(ctx context.Context, serviceName, key, value, projectID, region string) error
	updateWorkerPoolAnnotationFunc       func(ctx context.Context, workerpoolName, key, value, projectID, region string) error
	updateServiceMinInstancesCalls       []updateInstancesCall
	updateServiceManualInstancesCalls    []updateInstancesCall
	updateWorkerPoolManualInstancesCalls []updateInstancesCall
	updateServiceAnnotationCalls         []updateAnnotationCall
	updateWorkerPoolAnnotationCalls      []updateAnnotationCall
}

func (m *mockCloudRunClient) GetServiceState(ctx context.Context, serviceName, projectID, region string) (int, map[string]string, error) {
	if m.getServiceStateFunc != nil {
		return m.getServiceStateFunc(ctx, serviceName, projectID, region)
	}
	if m.getServiceInstanceCountFunc != nil {
		count, err := m.getServiceInstanceCountFunc(ctx, serviceName, projectID, region)
		return count, nil, err
	}
	return 0, nil, nil
}

func (m *mockCloudRunClient) GetWorkerPoolState(ctx context.Context, workerpoolName, projectID, region string) (int, map[string]string, error) {
	if m.getWorkerPoolStateFunc != nil {
		return m.getWorkerPoolStateFunc(ctx, workerpoolName, projectID, region)
	}
	if m.getWorkerPoolInstanceCountFunc != nil {
		count, err := m.getWorkerPoolInstanceCountFunc(ctx, workerpoolName, projectID, region)
		return count, nil, err
	}
	return 0, nil, nil
}

func (m *mockCloudRunClient) UpdateServiceMinInstances(ctx context.Context, serviceName string, instances int, projectID, region string) error {
	m.mu.Lock()
	m.updateServiceMinInstancesCalls = append(m.updateServiceMinInstancesCalls, updateInstancesCall{name: serviceName, instances: instances, projectID: projectID, region: region})
	m.mu.Unlock()
	if m.updateServiceMinInstancesFunc != nil {
		return m.updateServiceMinInstancesFunc(ctx, serviceName, instances, projectID, region)
	}
	return nil
}

func (m *mockCloudRunClient) UpdateServiceManualInstances(ctx context.Context, serviceName string, instances int, projectID, region string) error {
	m.mu.Lock()
	m.updateServiceManualInstancesCalls = append(m.updateServiceManualInstancesCalls, updateInstancesCall{name: serviceName, instances: instances, projectID: projectID, region: region})
	m.mu.Unlock()
	if m.updateServiceManualInstancesFunc != nil {
		return m.updateServiceManualInstancesFunc(ctx, serviceName, instances, projectID, region)
	}
	return nil
}

func (m *mockCloudRunClient) UpdateWorkerPoolManualInstances(ctx context.Context, workerpoolName string, instances int, projectID, region string) error {
	m.mu.Lock()
	m.updateWorkerPoolManualInstancesCalls = append(m.updateWorkerPoolManualInstancesCalls, updateInstancesCall{name: workerpoolName, instances: instances, projectID: projectID, region: region})
	m.mu.Unlock()
	if m.updateWorkerPoolManualInstancesFunc != nil {
		return m.updateWorkerPoolManualInstancesFunc(ctx, workerpoolName, instances, projectID, region)
	}
	return nil
}

func (m *mockCloudRunClient) UpdateServiceAnnotation(ctx context.Context, serviceName, key, value, projectID, region string) error {
	m.mu.Lock()
	m.updateServiceAnnotationCalls = append(m.updateServiceAnnotationCalls, updateAnnotationCall{name: serviceName, key: key, value: value, projectID: projectID, region: region})
	m.mu.Unlock()
	if m.updateServiceAnnotationFunc != nil {
		return m.updateServiceAnnotationFunc(ctx, serviceName, key, value, projectID, region)
	}
	return nil
}

func (m *mockCloudRunClient) UpdateWorkerPoolAnnotation(ctx context.Context, workerpoolName, key, value, projectID, region string) error {
	m.mu.Lock()
	m.updateWorkerPoolAnnotationCalls = append(m.updateWorkerPoolAnnotationCalls, updateAnnotationCall{name: workerpoolName, key: key, value: value, projectID: projectID, region: region})
	m.mu.Unlock()
	if m.updateWorkerPoolAnnotationFunc != nil {
		return m.updateWorkerPoolAnnotationFunc(ctx, workerpoolName, key, value, projectID, region)
	}
	return nil
}

func TestInstanceCountProvider(t *testing.T) {
	ctx := context.Background()
	projectID := "test-project"
	location := "test-location"
	serviceName := "test-service"
	workerpoolName := "test-workerpool"

	t.Run("getInstanceCount_serviceInstances", func(t *testing.T) {
		mockClient := &mockCloudRunClient{
			getServiceInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				if name == serviceName && proj == projectID && loc == location {
					return 2, nil
				}
				return 0, nil
			},
		}
		info := WorkloadInfo{
			WorkloadType: WorkloadTypeService,
			ProjectID:    projectID,
			Location:     location,
			Name:         serviceName,
		}
		got, err := GetInstanceCount(ctx, mockClient, info)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != 2 {
			t.Errorf("got %d, want 2", got)
		}
	})

	t.Run("getInstanceCount_workerPoolInstances", func(t *testing.T) {
		mockClient := &mockCloudRunClient{
			getWorkerPoolInstanceCountFunc: func(ctx context.Context, name, proj, loc string) (int, error) {
				if name == workerpoolName && proj == projectID && loc == location {
					return 4, nil
				}
				return 0, nil
			},
		}
		info := WorkloadInfo{
			WorkloadType: WorkloadTypeWorkerPool,
			ProjectID:    projectID,
			Location:     location,
			Name:         workerpoolName,
		}
		got, err := GetInstanceCount(ctx, mockClient, info)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != 4 {
			t.Errorf("got %d, want 4", got)
		}
	})

	t.Run("getWorkloadState_serviceReturnsCountAndAnnotations", func(t *testing.T) {
		wantAnnotations := map[string]string{ScalerTypesAnnotationKey: "kafka"}
		mockClient := &mockCloudRunClient{
			getServiceStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				if name == serviceName && proj == projectID && loc == location {
					return 3, wantAnnotations, nil
				}
				return 0, nil, nil
			},
		}
		info := WorkloadInfo{
			WorkloadType: WorkloadTypeService,
			ProjectID:    projectID,
			Location:     location,
			Name:         serviceName,
		}
		got, err := GetWorkloadState(ctx, mockClient, info)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.InstanceCount != 3 || !reflect.DeepEqual(got.Annotations, wantAnnotations) {
			t.Errorf("got %+v, want count=3 annotations=%v", got, wantAnnotations)
		}
	})

	t.Run("getWorkloadState_workerPoolReturnsCountAndAnnotations", func(t *testing.T) {
		wantAnnotations := map[string]string{ScalerTypesAnnotationKey: "gcp-pubsub,kafka"}
		mockClient := &mockCloudRunClient{
			getWorkerPoolStateFunc: func(ctx context.Context, name, proj, loc string) (int, map[string]string, error) {
				if name == workerpoolName && proj == projectID && loc == location {
					return 6, wantAnnotations, nil
				}
				return 0, nil, nil
			},
		}
		info := WorkloadInfo{
			WorkloadType: WorkloadTypeWorkerPool,
			ProjectID:    projectID,
			Location:     location,
			Name:         workerpoolName,
		}
		got, err := GetWorkloadState(ctx, mockClient, info)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.InstanceCount != 6 || !reflect.DeepEqual(got.Annotations, wantAnnotations) {
			t.Errorf("got %+v, want count=6 annotations=%v", got, wantAnnotations)
		}
	})
}
