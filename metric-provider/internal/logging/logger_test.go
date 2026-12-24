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

package logging

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"strings"
	"testing"

	cloudlogging "cloud.google.com/go/logging"
)

func TestFormatKVs(t *testing.T) {
	tests := []struct {
		name string
		kvs  []interface{}
		want string
	}{
		{
			name: "empty kvs",
			kvs:  []interface{}{},
			want: "",
		},
		{
			name: "single key value pair",
			kvs:  []interface{}{"key1", "value1"},
			want: " key1=value1",
		},
		{
			name: "multiple key value pairs",
			kvs:  []interface{}{"key1", "value1", "key2", 123},
			want: " key1=value1 key2=123",
		},
		{
			name: "key without value",
			kvs:  []interface{}{"key1"},
			want: " key1=",
		},
		{
			name: "key with struct value",
			kvs:  []interface{}{"key1", struct{ A string }{A: "test"}},
			want: " key1={A:test}",
		},
		{
			name: "key with nil value",
			kvs:  []interface{}{"key1", nil},
			want: " key1=<nil>",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ls := logSink{}
			if got := ls.formatKVs(tt.kvs); got != tt.want {
				t.Errorf("formatKVs() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestInitilization(t *testing.T) {
	oldStdout := os.Stdout
	oldStderr := os.Stderr
	rOut, wOut, _ := os.Pipe()
	rErr, wErr, _ := os.Pipe()
	os.Stdout = wOut
	os.Stderr = wErr

	logger := NewLogger()
	logger.Info("test info")
	logger.Error(errors.New("test error"), "test error message")

	wOut.Close()
	wErr.Close()
	os.Stdout = oldStdout
	os.Stderr = oldStderr

	var bufOut bytes.Buffer
	io.Copy(&bufOut, rOut)
	rOut.Close()

	var bufErr bytes.Buffer
	io.Copy(&bufErr, rErr)
	rErr.Close()

	if !strings.Contains(bufOut.String(), "[INFO]") {
		t.Errorf("Info log not found in stdout")
	}

	errOutput := bufErr.String()
	clientError := "[ERROR] [METRIC-PROVIDER] Failed to initialize Google Cloud Logging client"
	projectIdError := "[ERROR] [METRIC-PROVIDER] Failed to get project ID"
	expectedErrorFromLogger := "[ERROR] [METRIC-PROVIDER] test error message: test error"

	if strings.Contains(errOutput, clientError) || strings.Contains(errOutput, projectIdError) {
		// Initialization failed, so the error from logger.Error should also be in stderr.
		if !strings.Contains(errOutput, expectedErrorFromLogger) {
			t.Errorf("Expected stderr to contain %q when initialization fails, but got %q", expectedErrorFromLogger, errOutput)
		}
	} else {
		// Initialization succeeded. Verify no unexpected errors.
		if !strings.Contains(errOutput, expectedErrorFromLogger) && len(errOutput) > 0 {
			t.Errorf("Unexpected error output in stderr: %q", errOutput)
		}
	}
}

func TestJSONFormatInitialization(t *testing.T) {
	// Set LOG_FORMAT to json
	os.Setenv("LOG_FORMAT", "json")
	defer os.Unsetenv("LOG_FORMAT")

	oldStdout := os.Stdout
	oldStderr := os.Stderr
	rOut, wOut, _ := os.Pipe()
	rErr, wErr, _ := os.Pipe()
	os.Stdout = wOut
	os.Stderr = wErr

	logger := NewLogger()
	logger.Info("test info", "key", "value")
	logger.Error(errors.New("test error"), "test error message", "errKey", "errVal")

	wOut.Close()
	wErr.Close()
	os.Stdout = oldStdout
	os.Stderr = oldStderr

	var bufOut bytes.Buffer
	io.Copy(&bufOut, rOut)
	rOut.Close()

	var bufErr bytes.Buffer
	io.Copy(&bufErr, rErr)
	rErr.Close()

	// Verify JSON structure in stdout
	outStr := bufOut.String()
	if !strings.Contains(outStr, `"severity":"INFO"`) {
		t.Errorf("Expected JSON info payload to contain severity INFO, got: %q", outStr)
	}
	if !strings.Contains(outStr, `"message":"test info"`) {
		t.Errorf("Expected JSON info payload to contain correct message, got: %q", outStr)
	}
	if !strings.Contains(outStr, `"key":"value"`) {
		t.Errorf("Expected JSON info payload to contain custom keys, got: %q", outStr)
	}

	// Verify JSON structure in stderr
	errStr := bufErr.String()

	// Error logging checks for initialization status inside original Error method,
	// which may print to stderr or cloudLogger depending on env, but we are testing stderr here.
	if !strings.Contains(errStr, `"severity":"ERROR"`) {
		t.Errorf("Expected JSON error payload to contain severity ERROR, got: %q", errStr)
	}
	if !strings.Contains(errStr, `"message":"test error message: test error"`) {
		t.Errorf("Expected JSON error payload to contain correct error message, got: %q", errStr)
	}
	if !strings.Contains(errStr, `"errKey":"errVal"`) {
		t.Errorf("Expected JSON error payload to contain custom err keys, got: %q", errStr)
	}
}

func TestScalerComponentAndVerbosityFiltering(t *testing.T) {
	t.Run("plainText_withScalerComponent_formatsScalerPrefixAndSuppressesDebug", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")
		oldStdout := os.Stdout
		rOut, wOut, _ := os.Pipe()
		os.Stdout = wOut

		logger := NewLogger().WithName("scaler")
		logger.Info("Recommendation was clamped to range", "resource", "projects/my-proj/locations/us-central1/workerpools/my-pool", "minReplicaCount", 1, "maxReplicaCount", 100)
		logger.V(1).Info("debug log should be suppressed")

		wOut.Close()
		os.Stdout = oldStdout

		var bufOut bytes.Buffer
		io.Copy(&bufOut, rOut)
		rOut.Close()

		outStr := bufOut.String()
		if !strings.Contains(outStr, "[INFO] [SCALER] Recommendation was clamped to range") {
			t.Errorf("Expected [INFO] [SCALER] prefix, got: %q", outStr)
		}
		if !strings.Contains(outStr, "resource=projects/my-proj/locations/us-central1/workerpools/my-pool") {
			t.Errorf("Expected resource key-value pair, got: %q", outStr)
		}
		if strings.Contains(outStr, "debug log should be suppressed") {
			t.Errorf("Expected V(1) debug log to be suppressed, got: %q", outStr)
		}
	})

	t.Run("jsonFormat_withScalerComponent_setsComponentScaler", func(t *testing.T) {
		os.Setenv("LOG_FORMAT", "json")
		defer os.Unsetenv("LOG_FORMAT")

		oldStdout := os.Stdout
		rOut, wOut, _ := os.Pipe()
		os.Stdout = wOut

		logger := NewLogger().WithName("scaler")
		logger.Info("Recommendation was clamped to range", "resource", "projects/my-proj/locations/us-central1/workerpools/my-pool", "minReplicaCount", 1, "maxReplicaCount", 100)

		wOut.Close()
		os.Stdout = oldStdout

		var bufOut bytes.Buffer
		io.Copy(&bufOut, rOut)
		rOut.Close()

		outStr := bufOut.String()
		if !strings.Contains(outStr, `"component":"scaler"`) {
			t.Errorf("Expected component scaler in JSON, got: %q", outStr)
		}
		if !strings.Contains(outStr, `"minReplicaCount":1`) || !strings.Contains(outStr, `"maxReplicaCount":100`) {
			t.Errorf("Expected numeric replica counts in JSON, got: %q", outStr)
		}
	})

	t.Run("withNonCremaComponentName_preservesMetricProviderComponent", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")
		oldStdout := os.Stdout
		rOut, wOut, _ := os.Pipe()
		os.Stdout = wOut

		logger := NewLogger().WithName("gcp_pubsub_scaler")
		logger.Info("polling pubsub subscription")

		wOut.Close()
		os.Stdout = oldStdout

		var bufOut bytes.Buffer
		io.Copy(&bufOut, rOut)
		rOut.Close()

		outStr := bufOut.String()
		if !strings.Contains(outStr, "[INFO] [METRIC-PROVIDER] polling pubsub subscription") {
			t.Errorf("Expected KEDA logger to preserve [METRIC-PROVIDER] component, got: %q", outStr)
		}
	})

	t.Run("plainText_scalerError_formatsScalerPrefixOnStderr", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")
		t.Setenv(enableCloudLoggingEnvVar, "false")

		_, errStr := captureOutput(t, func() {
			logger := NewLogger().WithName("scaler")
			logger.Error(errors.New("quota exceeded"), "Failed to scale my-service", "resource", "my-service")
		})

		if want := "[ERROR] [SCALER] Failed to scale my-service: quota exceeded"; !strings.Contains(errStr, want) {
			t.Errorf("Expected stderr to contain %q, got: %q", want, errStr)
		}
		if want := "resource=my-service"; !strings.Contains(errStr, want) {
			t.Errorf("Expected stderr to contain %q, got: %q", want, errStr)
		}
	})

	t.Run("jsonFormat_scalerError_setsComponentScalerOnStderr", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "json")
		t.Setenv(enableCloudLoggingEnvVar, "false")

		_, errStr := captureOutput(t, func() {
			logger := NewLogger().WithName("scaler")
			logger.Error(errors.New("quota exceeded"), "Failed to scale my-service", "resource", "my-service")
		})

		for _, want := range []string{`"severity":"ERROR"`, `"component":"scaler"`, `"message":"Failed to scale my-service: quota exceeded"`, `"resource":"my-service"`} {
			if !strings.Contains(errStr, want) {
				t.Errorf("Expected stderr to contain %s, got: %q", want, errStr)
			}
		}
	})

	t.Run("withNonCremaNameAfterScaler_keepsScalerComponent", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")

		outStr, _ := captureOutput(t, func() {
			logger := NewLogger().WithName("scaler").WithName("other")
			logger.Info("still the scaler")
		})

		if want := "[INFO] [SCALER] still the scaler"; !strings.Contains(outStr, want) {
			t.Errorf("Expected stdout to contain %q, got: %q", want, outStr)
		}
	})

	t.Run("withMetricProviderNameAfterScaler_switchesComponentBack", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")

		outStr, _ := captureOutput(t, func() {
			logger := NewLogger().WithName("scaler").WithName("metric-provider")
			logger.Info("back to the metric provider")
		})

		if want := "[INFO] [METRIC-PROVIDER] back to the metric provider"; !strings.Contains(outStr, want) {
			t.Errorf("Expected stdout to contain %q, got: %q", want, outStr)
		}
	})
}

// captureOutput runs fn with os.Stdout and os.Stderr redirected and returns what fn wrote to each.
// fn must create its logger itself: NewLogger binds to the streams that are current when it runs.
func captureOutput(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	oldStdout, oldStderr := os.Stdout, os.Stderr
	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout, os.Stderr = wOut, wErr
	defer func() { os.Stdout, os.Stderr = oldStdout, oldStderr }()

	fn()

	wOut.Close()
	wErr.Close()
	var bufOut, bufErr bytes.Buffer
	io.Copy(&bufOut, rOut)
	io.Copy(&bufErr, rErr)
	rOut.Close()
	rErr.Close()
	return bufOut.String(), bufErr.String()
}

type fakeCloudErrorLogger struct {
	entries []cloudlogging.Entry
}

func (f *fakeCloudErrorLogger) Log(entry cloudlogging.Entry) {
	f.entries = append(f.entries, entry)
}

func TestCloudLoggingErrorAlsoWritesToStderr(t *testing.T) {
	for _, tc := range []struct {
		name       string
		jsonFormat bool
		wantStderr string
	}{
		{
			name:       "plain text",
			jsonFormat: false,
			wantStderr: "[ERROR] [METRIC-PROVIDER] Failed to create server: boom  key=val",
		},
		{
			name:       "json",
			jsonFormat: true,
			wantStderr: `"message":"Failed to create server: boom"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var errBuf bytes.Buffer
			cloud := &fakeCloudErrorLogger{}
			sink := logSink{
				stdOutLogger: log.New(io.Discard, "", 0),
				stdErrLogger: log.New(&errBuf, "", 0),
				cloudLogger:  cloud,
				jsonFormat:   tc.jsonFormat,
			}

			sink.Error(errors.New("boom"), "Failed to create server", "key", "val")

			if len(cloud.entries) != 1 {
				t.Fatalf("got %d cloud logging entries, want 1", len(cloud.entries))
			}
			if cloud.entries[0].Severity != cloudlogging.Error {
				t.Errorf("cloud logging severity = %v, want %v", cloud.entries[0].Severity, cloudlogging.Error)
			}
			if !strings.Contains(errBuf.String(), tc.wantStderr) {
				t.Errorf("stderr = %q, want substring %q", errBuf.String(), tc.wantStderr)
			}
		})
	}
}

func TestNewLoggerWithCloser_DisabledReturnsNoopCloser(t *testing.T) {
	t.Setenv(enableCloudLoggingEnvVar, "false")
	_, closeFn := NewLoggerWithCloser()
	if err := closeFn(); err != nil {
		t.Errorf("closeFn() returned unexpected error: %v", err)
	}
}
