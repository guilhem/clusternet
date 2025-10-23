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

package main

import (
	"context"
	"encoding/json"
	"fmt"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/klog/v2"

	hubwebhook "github.com/clusternet/clusternet/pkg/hub/webhook"
)

// Example custom validator that validates Pod resources
// This is a simple example that checks if pods have resource limits set

// ValidatePodResourceLimits validates that pods have resource limits configured
func ValidatePodResourceLimits(ctx context.Context, req *admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
	// Check if this is a Pod resource
	if req.Kind.Kind != "Pod" {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: true,
		}, nil
	}

	// Parse the Pod object
	var pod corev1.Pod
	if err := json.Unmarshal(req.Object.Raw, &pod); err != nil {
		klog.Errorf("Failed to unmarshal pod: %v", err)
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("Failed to parse pod: %v", err),
			},
		}, nil
	}

	// Validate that all containers have resource limits
	var missingLimits []string
	for _, container := range pod.Spec.Containers {
		if container.Resources.Limits == nil ||
			(container.Resources.Limits.Cpu().IsZero() && container.Resources.Limits.Memory().IsZero()) {
			missingLimits = append(missingLimits, container.Name)
		}
	}

	if len(missingLimits) > 0 {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("Containers missing resource limits: %v", missingLimits),
				Code:    403,
			},
		}, nil
	}

	// All containers have limits, allow the request
	return &admissionv1.AdmissionResponse{
		UID:     req.UID,
		Allowed: true,
	}, nil
}

// ValidateNamespaceLabels validates that namespaces have required labels
func ValidateNamespaceLabels(ctx context.Context, req *admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
	// Check if this is a Namespace resource
	if req.Kind.Kind != "Namespace" {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: true,
		}, nil
	}

	// Parse the Namespace object
	var namespace corev1.Namespace
	if err := json.Unmarshal(req.Object.Raw, &namespace); err != nil {
		klog.Errorf("Failed to unmarshal namespace: %v", err)
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("Failed to parse namespace: %v", err),
			},
		}, nil
	}

	// Required labels
	requiredLabels := []string{"team", "environment", "cost-center"}
	var missingLabels []string

	for _, label := range requiredLabels {
		if _, exists := namespace.Labels[label]; !exists {
			missingLabels = append(missingLabels, label)
		}
	}

	if len(missingLabels) > 0 {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("Namespace missing required labels: %v", missingLabels),
				Code:    403,
			},
		}, nil
	}

	return &admissionv1.AdmissionResponse{
		UID:     req.UID,
		Allowed: true,
	}, nil
}

// ValidateDeploymentReplicas ensures deployments in production have at least 2 replicas
func ValidateDeploymentReplicas(ctx context.Context, req *admissionv1.AdmissionRequest) (*admissionv1.AdmissionResponse, error) {
	// This example shows how to access the old object for UPDATE operations

	var deployment map[string]interface{}
	if err := json.Unmarshal(req.Object.Raw, &deployment); err != nil {
		klog.Errorf("Failed to unmarshal deployment: %v", err)
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: fmt.Sprintf("Failed to parse deployment: %v", err),
			},
		}, nil
	}

	// Get replicas from spec
	spec, ok := deployment["spec"].(map[string]interface{})
	if !ok {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: true, // If we can't parse, allow it
		}, nil
	}

	replicas, ok := spec["replicas"].(float64)
	if !ok {
		// Default replicas is 1
		replicas = 1
	}

	// Check if namespace is production
	namespace := req.Namespace
	isProd := false
	// In a real implementation, you would fetch the namespace and check its labels
	// For this example, we'll just check the name
	if namespace == "production" || namespace == "prod" {
		isProd = true
	}

	if isProd && replicas < 2 {
		return &admissionv1.AdmissionResponse{
			UID:     req.UID,
			Allowed: false,
			Result: &metav1.Status{
				Message: "Production deployments must have at least 2 replicas for high availability",
				Code:    403,
			},
		}, nil
	}

	return &admissionv1.AdmissionResponse{
		UID:     req.UID,
		Allowed: true,
	}, nil
}

// Example of how to register these validators in the hub
func RegisterCustomValidators(handler *hubwebhook.HubHandler) {
	// Register the pod resource limits validator
	handler.RegisterValidator("validate-pod-security", ValidatePodResourceLimits)

	// Register the namespace labels validator
	handler.RegisterValidator("validate-namespace-labels", ValidateNamespaceLabels)

	// Register the deployment replicas validator
	handler.RegisterValidator("validate-deployments", ValidateDeploymentReplicas)

	klog.Info("Registered all custom validators")
}

// Example main function showing integration
func main() {
	// This is a simplified example showing how validators would be registered
	// In a real implementation, this would be part of the hub initialization

	// Create webhook handler (in real code, pass actual clusternetClient)
	// handler := hubwebhook.NewHubHandler(clusternetClient)

	// Register custom validators
	// RegisterCustomValidators(handler)

	// The rest of the hub initialization would continue...

	klog.Info("Example: See RegisterCustomValidators function for integration")
}
