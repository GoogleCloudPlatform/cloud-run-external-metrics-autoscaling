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

package scaling

import (
	"context"
	"crema/metric-provider/api"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"crema/metric-provider/internal/clients"
	"crema/metric-provider/internal/logging"
	"crema/metric-provider/internal/resolvers"

	kedav1alpha1 "github.com/kedacore/keda/v2/apis/keda/v1alpha1"
	"github.com/kedacore/keda/v2/pkg/scalers/scalersconfig"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestBuilderFactory_MakeBuilders(t *testing.T) {
	t.Run("successful scaler creation", func(t *testing.T) {
		logger := logging.NewLogger()
		secretClient := &clients.StubSecretManagerClient{
			ProjectID: "test-project",
		}
		authResolver := resolvers.NewAuthResolver(secretClient)
		factory := NewBuilderFactory(authResolver, 1*time.Second, &logger)
		scaledObject := &kedav1alpha1.ScaledObject{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-scaledobject",
				Namespace: "test-namespace",
			},
			Spec: kedav1alpha1.ScaledObjectSpec{
				ScaleTargetRef: &kedav1alpha1.ScaleTarget{
					Name: "test-deployment",
				},
				Triggers: []kedav1alpha1.ScaleTriggers{
					{
						Type: "external",
						Metadata: map[string]string{
							"scalerAddress": "localhost:9090",
						},
					},
				},
			},
		}

		builders, err := factory.MakeBuilders(context.Background(), scaledObject, nil, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(builders) != 1 {
			t.Fatalf("len(builders) = %d, want 1", len(builders))
		}
		if builders[0].Scaler == nil {
			t.Errorf("expected non-nil Scaler")
		}
	})

	t.Run("unknown scaler type", func(t *testing.T) {
		logger := logging.NewLogger()
		secretClient := &clients.StubSecretManagerClient{
			ProjectID: "test-project",
		}
		authResolver := resolvers.NewAuthResolver(secretClient)
		factory := NewBuilderFactory(authResolver, 1*time.Second, &logger)
		scaledObjectWithUnknownScaler := &kedav1alpha1.ScaledObject{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-scaledobject-unknown",
				Namespace: "test-namespace",
			},
			Spec: kedav1alpha1.ScaledObjectSpec{
				ScaleTargetRef: &kedav1alpha1.ScaleTarget{
					Name: "test-deployment",
				},
				Triggers: []kedav1alpha1.ScaleTriggers{
					{
						Type: "unknown-scaler",
					},
				},
			},
		}

		builders, err := factory.MakeBuilders(context.Background(), scaledObjectWithUnknownScaler, nil, false)
		if err == nil {
			t.Errorf("expected error for unknown scaler type, got nil")
		}
		if builders == nil {
			t.Errorf("expected non-nil builders slice")
		}
		if len(builders) != 0 {
			t.Errorf("len(builders) = %d, want 0", len(builders))
		}
	})

	t.Run("successful scaler creation with auth", func(t *testing.T) {
		logger := logging.NewLogger()
		secretClient := &clients.StubSecretManagerClient{
			Secrets: map[string]string{
				"projects/test-project/secrets/test-secret/versions/latest": "test-secret-value",
			},
			ProjectID: "test-project",
		}
		authResolver := resolvers.NewAuthResolver(secretClient)
		factory := NewBuilderFactory(authResolver, 1*time.Second, &logger)
		scaledObject := &kedav1alpha1.ScaledObject{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-scaledobject",
				Namespace: "test-namespace",
			},
			Spec: kedav1alpha1.ScaledObjectSpec{
				ScaleTargetRef: &kedav1alpha1.ScaleTarget{
					Name: "test-deployment",
				},
				Triggers: []kedav1alpha1.ScaleTriggers{
					{
						Type: "external",
						Metadata: map[string]string{
							"scalerAddress": "localhost:9090",
						},
						AuthenticationRef: &kedav1alpha1.AuthenticationRef{
							Name: "test-auth",
						},
					},
				},
			},
		}
		triggerAuths := []api.TriggerAuthentication{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-auth",
				},
				Spec: api.TriggerAuthenticationSpec{
					GCPSecretManager: &kedav1alpha1.GCPSecretManager{
						Secrets: []kedav1alpha1.GCPSecretManagerSecret{
							{
								Parameter: "test-param",
								ID:        "test-secret",
								Version:   "latest",
							},
						},
					},
				},
			},
		}

		builders, err := factory.MakeBuilders(context.Background(), scaledObject, triggerAuths, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(builders) != 1 {
			t.Fatalf("len(builders) = %d, want 1", len(builders))
		}
		if builders[0].Scaler == nil {
			t.Errorf("expected non-nil Scaler")
		}
		if got := builders[0].ScalerConfig.AuthParams["test-param"]; got != "test-secret-value" {
			t.Errorf("AuthParams[test-param] = %q, want %q", got, "test-secret-value")
		}
	})
}

func TestBuildScaler_RecognizesAddedKedaScalers(t *testing.T) {
	added := []string{
		"azure-cosmosdb",
		"clickhouse",
		"elastic-forecast",
		"forgejo-runner",
		"gcp-spanner",
		"opensearch",
		"solace-direct-messaging",
		"solarwinds",
		"splunk-observability",
		"sumologic",
	}
	for _, triggerType := range added {
		t.Run(triggerType, func(t *testing.T) {
			cfg := &scalersconfig.ScalerConfig{
				TriggerType:     triggerType,
				TriggerMetadata: map[string]string{},
				AuthParams:      map[string]string{},
			}
			scaler, err := buildScaler(context.Background(), triggerType, cfg)
			if scaler != nil {
				defer scaler.Close(context.Background())
			}
			if err != nil && strings.Contains(err.Error(), "no scaler found") {
				t.Errorf("buildScaler(%q) returned unexpected unknown-scaler error: %v", triggerType, err)
			}
		})
	}
}

func TestBuildScaler_MatchesKedaScalers(t *testing.T) {
	excludedKedaScalers := map[string]bool{
		"cpu":                 true,
		"external-mock":       true,
		"kubernetes-resource": true,
		"kubernetes-workload": true,
		"memory":              true,
	}
	cremaOnlyScalers := map[string]bool{
		"stan": true,
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	cremaCases := parseBuildScalerCases(t, filepath.Join(filepath.Dir(thisFile), "builder_factory.go"))

	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	cmd := exec.Command(goBin, "list", "-m", "-f", "{{.Dir}}", "github.com/kedacore/keda/v2")
	cmd.Dir = filepath.Dir(thisFile)
	cmd.Env = append(cmd.Environ(), "GOTOOLCHAIN=local")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("failed to locate keda module directory: %v\n%s", err, out)
	}
	kedaDir := strings.TrimSpace(string(out))
	kedaCases := parseBuildScalerCases(t, filepath.Join(kedaDir, "pkg", "scaling", "scalers_builder.go"))

	var missing []string
	for name := range kedaCases {
		if excludedKedaScalers[name] {
			if cremaCases[name] {
				t.Errorf("scaler %q is in excludedKedaScalers but handled in CREMA buildScaler", name)
			}
			continue
		}
		if !cremaCases[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("KEDA scalers missing from CREMA buildScaler: %v", missing)
	}

	var extra []string
	for name := range cremaCases {
		if cremaOnlyScalers[name] {
			continue
		}
		if !kedaCases[name] {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		t.Errorf("CREMA buildScaler handles scalers absent from KEDA: %v", extra)
	}

	for name := range excludedKedaScalers {
		if !kedaCases[name] {
			t.Errorf("excludedKedaScalers contains %q, which is no longer in KEDA", name)
		}
	}
}

func parseBuildScalerCases(t *testing.T, path string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("failed to parse %s: %v", path, err)
	}
	cases := make(map[string]bool)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "buildScaler" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range cc.List {
				lit, ok := expr.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatalf("failed to unquote case literal %s in %s: %v", lit.Value, path, err)
				}
				cases[val] = true
			}
			return true
		})
	}
	if len(cases) == 0 {
		t.Fatalf("found no switch cases in buildScaler in %s", path)
	}
	return cases
}
