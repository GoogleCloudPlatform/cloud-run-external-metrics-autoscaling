#
# Copyright 2025 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#

# This Dockerfile builds CREMA into a container image.
ARG SRC_DIR=/

# --- Go Builder ---
FROM mirror.gcr.io/library/golang:1.27.5-alpine AS go_builder
ARG SRC_DIR

WORKDIR /app/metric-provider

# Download Go modules before copying source so dependency layers stay cached.
COPY ${SRC_DIR}/metric-provider/go.mod ${SRC_DIR}/metric-provider/go.sum ./
RUN go mod download

# Copy the Go source and build a static binary for the scratch runtime image.
COPY ${SRC_DIR}/metric-provider ./
RUN CGO_ENABLED=0 GOOS=linux go build -o main -ldflags "-w -s" . && \
    chmod +x main

# --- Final Image ---
FROM scratch
ARG SRC_DIR

ENV APP_DIR=/app
WORKDIR $APP_DIR

# Copy Go app
COPY --from=go_builder /app/metric-provider/main $APP_DIR/metric-provider

EXPOSE 8080

CMD ["/app/metric-provider"]
