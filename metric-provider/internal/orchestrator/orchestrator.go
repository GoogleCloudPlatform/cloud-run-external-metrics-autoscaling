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

package orchestrator

import (
	"context"

	"crema/metric-provider/api"
	"crema/metric-provider/internal/scaling"

	"github.com/go-logr/logr"
	kedav1alpha1 "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
)

// WorkloadScaler scales Cloud Run workloads from the metrics collected for them.
type WorkloadScaler interface {
	Scale(ctx context.Context, req *scaling.ScaleRequest) (*scaling.ScaleResponse, error)
}

type BuilderFactory interface {
	MakeBuilders(ctx context.Context, scaledObject *kedav1alpha1.ScaledObject, triggerAuths []api.TriggerAuthentication, asMetricSource bool) ([]scaling.ScalerBuilder, error)
}

type StateProvider interface {
	GetScaledObjectState(ctx context.Context, scaledObject *kedav1alpha1.ScaledObject, scalerBuilders []scaling.ScalerBuilder) (scaling.ScaledObjectState, error)
}

// The orchestrator is responsible for retrieving configuration, using it to fetch metrics, and sending the metrics to the scaling system.
type Orchestrator struct {
	workloadScaler WorkloadScaler
	cremaConfig    *api.CremaConfig
	builderFactory BuilderFactory
	stateProvider  StateProvider
	logger         *logr.Logger
}

// Create a new Orchestrator. The zero value is not usable.
func New(
	workloadScaler WorkloadScaler,
	cremaConfig *api.CremaConfig,
	builderFactory BuilderFactory,
	stateProvider StateProvider,
	logger *logr.Logger,
) *Orchestrator {
	return &Orchestrator{
		workloadScaler: workloadScaler,
		cremaConfig:    cremaConfig,
		builderFactory: builderFactory,
		stateProvider:  stateProvider,
		logger:         logger,
	}
}

// RefreshMetrics fetches metrics for all scaled objects and sends them in a single request to Scaler
func (o *Orchestrator) RefreshMetrics(ctx context.Context) error {
	o.logger.Info("Starting metric collection cycle")

	kedaScaledObjects := scaling.ToKedaScaledObjects(o.cremaConfig)
	triggerAuthentications := o.cremaConfig.Spec.TriggerAuthentications

	var scaledObjectMetrics []*scaling.ScaledObjectMetrics

	for _, kedaScaledObject := range kedaScaledObjects {
		metrics, err := o.refreshMetricsForScaledObject(ctx, &kedaScaledObject, triggerAuthentications)
		if err != nil {
			continue
		}
		scaledObjectMetrics = append(scaledObjectMetrics, metrics)
	}

	if len(scaledObjectMetrics) > 0 {
		scaleRequest := &scaling.ScaleRequest{
			ScaledObjectMetrics: scaledObjectMetrics,
		}
		o.logger.Info("Sending scale request", "scaleRequest", scaleRequest)
		response, err := o.workloadScaler.Scale(ctx, scaleRequest)
		if err != nil {
			o.logger.Error(err, "Failed to send scale request")
			return err
		}
		o.logger.Info("Received scale response", "response", response)
	} else {
		o.logger.Info("No objects to scale; skipping scale request")
	}
	return nil
}

func (o *Orchestrator) refreshMetricsForScaledObject(
	ctx context.Context,
	kedaScaledObject *kedav1alpha1.ScaledObject,
	triggerAuthentications []api.TriggerAuthentication,
) (*scaling.ScaledObjectMetrics, error) {
	logger := o.logger.WithValues("scaleTargetName", kedaScaledObject.Spec.ScaleTargetRef.Name)
	builders, err := o.builderFactory.MakeBuilders(ctx, kedaScaledObject, triggerAuthentications /*asMetricSource=*/, true)

	if err != nil {
		logger.Error(err, "Unable to refresh metrics")
		return nil, err
	}
	defer closeScalers(ctx, logger, builders)

	scaledObjectState, err := o.stateProvider.GetScaledObjectState(ctx, kedaScaledObject, builders)
	if err != nil {
		o.logger.Error(err, "Unable to refresh metrics")
		return nil, err
	}

	return &scaling.ScaledObjectMetrics{
		ScaledObject: scaling.ToScaledObject(kedaScaledObject.Spec),
		Metrics:      toMetrics(scaledObjectState),
		IsActive:     scaledObjectState.IsActive,
	}, nil
}

func toMetrics(scaledObjectState scaling.ScaledObjectState) []*scaling.Metric {
	var metrics []*scaling.Metric
	for _, metricAndTargetValue := range scaledObjectState.MetricAndTargetValues {
		metricValue := metricAndTargetValue.MetricValue
		m := &scaling.Metric{
			Value:       metricValue,
			TriggerID:   metricAndTargetValue.TriggerName,
			TriggerType: metricAndTargetValue.TriggerType,
		}
		scaling.PopulateTargetValue(metricAndTargetValue.TargetValue, m)
		metrics = append(metrics, m)
	}
	return metrics
}

func closeScalers(ctx context.Context, logger logr.Logger, builders []scaling.ScalerBuilder) {
	for _, b := range builders {
		if b.Scaler == nil {
			continue
		}
		if err := b.Scaler.Close(ctx); err != nil {
			logger.Error(err, "Failed to close scaler", "scaler", b.ScalerConfig.TriggerType)
		}
	}
}

