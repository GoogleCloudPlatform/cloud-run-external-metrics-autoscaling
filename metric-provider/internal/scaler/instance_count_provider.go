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

import "context"

// CloudRunClient defines the Cloud Run operations needed by the scaler.
type CloudRunClient interface {
	GetServiceState(ctx context.Context, serviceName, projectID, region string) (int, map[string]string, error)
	GetWorkerPoolState(ctx context.Context, workerpoolName, projectID, region string) (int, map[string]string, error)
	UpdateServiceMinInstances(ctx context.Context, serviceName string, instances int, projectID, region string) error
	UpdateServiceManualInstances(ctx context.Context, serviceName string, instances int, projectID, region string) error
	UpdateWorkerPoolManualInstances(ctx context.Context, workerpoolName string, instances int, projectID, region string) error
	UpdateServiceAnnotation(ctx context.Context, serviceName, key, value, projectID, region string) error
	UpdateWorkerPoolAnnotation(ctx context.Context, workerpoolName, key, value, projectID, region string) error
}

// WorkloadState holds the current scaling state read from a Cloud Run service or worker pool.
type WorkloadState struct {
	InstanceCount int
	Annotations   map[string]string
}

// GetWorkloadState gets the last requested instance count and annotations for a given workload.
func GetWorkloadState(ctx context.Context, cloudRunClient CloudRunClient, workloadInfo WorkloadInfo) (WorkloadState, error) {
	var (
		count       int
		annotations map[string]string
		err         error
	)
	if workloadInfo.WorkloadType == WorkloadTypeService {
		count, annotations, err = cloudRunClient.GetServiceState(ctx, workloadInfo.Name, workloadInfo.ProjectID, workloadInfo.Location)
	} else {
		count, annotations, err = cloudRunClient.GetWorkerPoolState(ctx, workloadInfo.Name, workloadInfo.ProjectID, workloadInfo.Location)
	}
	if err != nil {
		return WorkloadState{}, err
	}
	return WorkloadState{
		InstanceCount: count,
		Annotations:   annotations,
	}, nil
}

// GetInstanceCount gets the last requested instance count for a given workload.
func GetInstanceCount(ctx context.Context, cloudRunClient CloudRunClient, workloadInfo WorkloadInfo) (int, error) {
	state, err := GetWorkloadState(ctx, cloudRunClient, workloadInfo)
	if err != nil {
		return 0, err
	}
	return state.InstanceCount, nil
}
