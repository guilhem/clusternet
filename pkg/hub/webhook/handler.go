/*
Copyright 2024 The Clusternet Authors.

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

package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/klog/v2"

	clusterapi "github.com/clusternet/clusternet/pkg/apis/clusters/v1beta1"
	clusternetClientSet "github.com/clusternet/clusternet/pkg/generated/clientset/versioned"
)

var (
	scheme = runtime.NewScheme()
	codecs = serializer.NewCodecFactory(scheme)
)

func init() {
	_ = admissionv1.AddToScheme(scheme)
}

// ValidatorFunc is a function that validates an admission request
type ValidatorFunc func(context.Context, *admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error)

// HubHandler handles webhook requests forwarded from agents
type HubHandler struct {
	clusternetClient clusternetClientSet.Interface

	// validators maps webhook names to their validation functions
	validators map[string]ValidatorFunc
	mu         sync.RWMutex
}

// NewHubHandler creates a new hub webhook handler
func NewHubHandler(clusternetClient clusternetClientSet.Interface) *HubHandler {
	return &HubHandler{
		clusternetClient: clusternetClient,
		validators:       make(map[string]ValidatorFunc),
	}
}

// RegisterValidator registers a validation function for a webhook
func (h *HubHandler) RegisterValidator(webhookName string, validator ValidatorFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.validators[webhookName] = validator
	klog.Infof("Registered validator for webhook %q", webhookName)
}

// UnregisterValidator removes a validation function
func (h *HubHandler) UnregisterValidator(webhookName string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.validators, webhookName)
	klog.Infof("Unregistered validator for webhook %q", webhookName)
}

// HandleWebhook handles a webhook request from an agent
// The path format is: /webhooks/<namespace>/<webhook-name>
func (h *HubHandler) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract namespace and webhook name from path
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 3 || pathParts[0] != "webhooks" {
		klog.Errorf("Invalid webhook path: %s", r.URL.Path)
		http.Error(w, "Invalid webhook path", http.StatusBadRequest)
		return
	}

	namespace := pathParts[1]
	webhookName := pathParts[2]

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		klog.Errorf("Failed to read request body: %v", err)
		http.Error(w, "Failed to read request", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// Parse AdmissionReview
	var admissionReview admissionv1.AdmissionReview
	if err := json.Unmarshal(body, &admissionReview); err != nil {
		klog.Errorf("Failed to parse admission review: %v", err)
		http.Error(w, "Invalid admission review", http.StatusBadRequest)
		return
	}

	if admissionReview.Request == nil {
		klog.Error("AdmissionReview request is nil")
		http.Error(w, "Invalid admission review: request is nil", http.StatusBadRequest)
		return
	}

	klog.V(4).Infof("Received webhook request for %s/%s: %s %s/%s",
		namespace, webhookName,
		admissionReview.Request.Operation,
		admissionReview.Request.Kind.Kind,
		admissionReview.Request.Name)

	// Get the validator for this webhook
	h.mu.RLock()
	validator, exists := h.validators[webhookName]
	h.mu.RUnlock()

	var response *admissionv1.AdmissionResponse
	if !exists {
		// No validator registered, use default validation logic
		klog.V(4).Infof("No validator registered for webhook %s, using default validation", webhookName)
		response = h.defaultValidate(context.TODO(), namespace, webhookName, admissionReview.Request)
	} else {
		// Call the registered validator
		response, err = validator(context.TODO(), admissionReview.Request)
		if err != nil {
			klog.Errorf("Validator returned error: %v", err)
			response = &admissionv1.AdmissionResponse{
				UID:     admissionReview.Request.UID,
				Allowed: false,
				Result: &metav1.Status{
					Message: fmt.Sprintf("validation failed: %v", err),
				},
			}
		}
	}

	// Ensure UID is set
	if response.UID == "" {
		response.UID = admissionReview.Request.UID
	}

	// Send response
	admissionReview.Response = response
	respBytes, err := json.Marshal(admissionReview)
	if err != nil {
		klog.Errorf("Failed to marshal response: %v", err)
		http.Error(w, "Failed to create response", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(respBytes); err != nil {
		klog.Errorf("Failed to write response: %v", err)
	}
}

// defaultValidate provides default validation logic when no validator is registered
func (h *HubHandler) defaultValidate(ctx context.Context, namespace, webhookName string, req *admissionv1.AdmissionRequest) *admissionv1.AdmissionResponse {
	// Fetch the webhook configuration to get the rules and settings
	mvwc, err := h.clusternetClient.ClustersV1beta1().
		ManagedValidatingWebhookConfigurations(namespace).
		Get(ctx, webhookName, metav1.GetOptions{})

	if err != nil {
		klog.Errorf("Failed to get ManagedValidatingWebhookConfiguration %s/%s: %v", namespace, webhookName, err)
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("failed to get webhook configuration: %v", err),
			},
		}
	}

	// Find the webhook in the configuration
	var webhook *clusterapi.ManagedValidatingWebhook
	for i := range mvwc.Spec.Webhooks {
		if mvwc.Spec.Webhooks[i].Name == webhookName {
			webhook = &mvwc.Spec.Webhooks[i]
			break
		}
	}

	if webhook == nil {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("webhook %s not found in configuration", webhookName),
			},
		}
	}

	// Default: allow the request
	// In a real implementation, you would:
	// 1. Check the rules to see if they match the request
	// 2. Apply custom validation logic
	// 3. Return appropriate response
	klog.V(4).Infof("Default validation for webhook %s: allowing request", webhookName)
	return &admissionv1.AdmissionResponse{
		UID:     req.UID,
		Allowed: true,
	}
}

// InstallRoutes installs the webhook routes on the given mux
func (h *HubHandler) InstallRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/webhooks/", h.HandleWebhook)
	klog.Info("Installed webhook routes at /webhooks/")
}
