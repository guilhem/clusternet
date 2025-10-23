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

package v1beta1

import (
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Important: Run "make generated" to regenerate code after modifying this file

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=mvwc,categories=clusternet
// +kubebuilder:printcolumn:name="WEBHOOKS",type=integer,JSONPath=`.status.webhookCount`
// +kubebuilder:printcolumn:name="STATUS",type=string,JSONPath=`.status.conditions[?(@.type=='Ready')].status`
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"

// ManagedValidatingWebhookConfiguration is the Schema for managed validating webhooks
// that are exposed on the agent and forward to the hub for validation.
// This resource should be created in the dedicated namespace of a managed cluster
// (e.g., clusternet-<cluster-id>) in the parent cluster.
// The agent watches this resource in its dedicated namespace and configures the webhook server accordingly.
type ManagedValidatingWebhookConfiguration struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ManagedValidatingWebhookConfigurationSpec   `json:"spec,omitempty"`
	Status ManagedValidatingWebhookConfigurationStatus `json:"status,omitempty"`
}

// ManagedValidatingWebhookConfigurationSpec defines the desired state of ManagedValidatingWebhookConfiguration
type ManagedValidatingWebhookConfigurationSpec struct {

	// Webhooks is a list of webhooks to be exposed on the agent.
	// Each webhook will be accessible at https://<agent-address>:<webhook-port>/validate/<webhook-name>
	// in the managed cluster.
	//
	// +required
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinItems=1
	Webhooks []ManagedValidatingWebhook `json:"webhooks"`

	// WebhookServerPort is the port on which the agent will expose the webhook server.
	// Defaults to 6443 if not specified.
	//
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=6443
	WebhookServerPort *int32 `json:"webhookServerPort,omitempty"`
}

// ManagedValidatingWebhook describes a validating webhook to be exposed on the agent
type ManagedValidatingWebhook struct {
	// Name is the name of the webhook. It must be unique within the configuration.
	// This will be used in the URL path: /validate/<name>
	//
	// +required
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// Rules describes what operations on what resources/subresources the webhook cares about.
	// The webhook will be called if any operation matches any of the rules.
	//
	// +optional
	// +kubebuilder:validation:MinItems=1
	Rules []admissionregistrationv1.RuleWithOperations `json:"rules,omitempty"`

	// FailurePolicy defines how unrecognized errors from the admission endpoint are handled.
	// Allowed values are Ignore or Fail. Defaults to Fail.
	//
	// +optional
	FailurePolicy *admissionregistrationv1.FailurePolicyType `json:"failurePolicy,omitempty"`

	// MatchPolicy defines how the "rules" list is used to match incoming requests.
	// Allowed values are "Exact" or "Equivalent".
	//
	// +optional
	MatchPolicy *admissionregistrationv1.MatchPolicyType `json:"matchPolicy,omitempty"`

	// NamespaceSelector decides whether to run the webhook on an object based on
	// whether the namespace for that object matches the selector.
	//
	// +optional
	NamespaceSelector *metav1.LabelSelector `json:"namespaceSelector,omitempty"`

	// ObjectSelector decides whether to run the webhook based on if the
	// object has matching labels.
	//
	// +optional
	ObjectSelector *metav1.LabelSelector `json:"objectSelector,omitempty"`

	// SideEffects states whether this webhook has side effects.
	//
	// +optional
	SideEffects *admissionregistrationv1.SideEffectClass `json:"sideEffects,omitempty"`

	// TimeoutSeconds specifies the timeout for this webhook.
	// After the timeout passes, the webhook call will be ignored or the API call will fail based on the failure policy.
	//
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=30
	TimeoutSeconds *int32 `json:"timeoutSeconds,omitempty"`

	// AdmissionReviewVersions is an ordered list of preferred `AdmissionReview`
	// versions the Webhook expects.
	//
	// +optional
	AdmissionReviewVersions []string `json:"admissionReviewVersions,omitempty"`
}

// ManagedValidatingWebhookConfigurationStatus defines the observed state of ManagedValidatingWebhookConfiguration
type ManagedValidatingWebhookConfigurationStatus struct {
	// Conditions represents the current state of the webhook configuration.
	//
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// WebhookCount is the number of webhooks in this configuration.
	//
	// +optional
	WebhookCount int32 `json:"webhookCount,omitempty"`

	// ActiveClusters lists the clusters where this webhook configuration is currently active.
	//
	// +optional
	ActiveClusters []string `json:"activeClusters,omitempty"`

	// LastSyncedTime is the last time the webhook configuration was successfully synchronized.
	//
	// +optional
	LastSyncedTime *metav1.Time `json:"lastSyncedTime,omitempty"`
}

// +kubebuilder:object:root=true
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// ManagedValidatingWebhookConfigurationList contains a list of ManagedValidatingWebhookConfiguration
type ManagedValidatingWebhookConfigurationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedValidatingWebhookConfiguration `json:"items"`
}
