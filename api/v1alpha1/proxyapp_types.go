/*
Copyright 2026.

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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ProxyAppType defines the exposure tier of a ProxyApp.
type ProxyAppType string

const (
	ProxyAppTypePublic   ProxyAppType = "public"
	ProxyAppTypePrivate  ProxyAppType = "private"
	ProxyAppTypeInternal ProxyAppType = "internal"
)

const (
	SchemeHTTP  = "http"
	SchemeHTTPS = "https"
)

const (
	// ConditionReady indicates whether the ProxyApp's routing resources are active and valid.
	ConditionReady = "Ready"

	ReasonReconciled         = "Reconciled"
	ReasonDomainInvalid      = "DomainInvalid"
	ReasonTypeDisabled       = "TypeDisabled"
	ReasonDomainConflict     = "DomainConflict"
	ReasonMiddlewareNotFound = "MiddlewareNotFound"
	ReasonReconcileError     = "ReconcileError"
)

// ProxyAppTarget defines the external backend IP, port, and scheme.
type ProxyAppTarget struct {
	// IP is the target IPv4 address. Must not be loopback (127.0.0.0/8) or link-local (169.254.0.0/16).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Pattern=`^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$`
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('127.')",message="target.ip must not be a loopback address"
	// +kubebuilder:validation:XValidation:rule="!self.startsWith('169.254.')",message="target.ip must not be a link-local address"
	IP string `json:"ip"`

	// Port is the target TCP port (1-65535).
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`

	// Scheme is the upstream protocol (http or https). Defaults to http.
	// +optional
	// +kubebuilder:validation:Enum=http;https
	// +kubebuilder:default=http
	Scheme string `json:"scheme,omitempty"`
}

// MiddlewareRef references an existing Traefik Middleware in the same namespace.
type MiddlewareRef struct {
	// Name is the name of the existing Traefik Middleware in the same namespace.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// ProxyAppSpec defines the desired state of ProxyApp.
type ProxyAppSpec struct {
	// Type selects the Traefik entryPoint and domain validation rule.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Enum=public;private;internal
	Type ProxyAppType `json:"type"`

	// Domain is the hostname routed to the external target.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^([a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)*[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`
	// +kubebuilder:validation:XValidation:rule="!self.matches('^[0-9.]+$')",message="domain must be a valid hostname, not an IP address"
	Domain string `json:"domain"`

	// Target defines the external backend IP, port, and scheme.
	// +kubebuilder:validation:Required
	Target ProxyAppTarget `json:"target"`

	// Middlewares is an optional ordered list of Traefik Middlewares in the same namespace.
	// +optional
	Middlewares []MiddlewareRef `json:"middlewares,omitempty"`
}

// ProxyAppStatus defines the observed state of ProxyApp.
type ProxyAppStatus struct {
	// Conditions represent the current state of the ProxyApp resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// EntryPoint is the Traefik entryPoint configured for this ProxyApp.
	// +optional
	EntryPoint string `json:"entryPoint,omitempty"`

	// URL is the external URL exposed for this ProxyApp.
	// +optional
	URL string `json:"url,omitempty"`

	// Target is a formatted summary of the target endpoint for display.
	// +optional
	Target string `json:"target,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=pa
// +kubebuilder:printcolumn:name="Type",type="string",JSONPath=".spec.type"
// +kubebuilder:printcolumn:name="Domain",type="string",JSONPath=".spec.domain"
// +kubebuilder:printcolumn:name="Target",type="string",JSONPath=".status.target"
// +kubebuilder:printcolumn:name="Ready",type="string",JSONPath=".status.conditions[?(@.type==\"Ready\")].status"
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// ProxyApp is the Schema for the proxyapps API.
type ProxyApp struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty,omitzero"`

	// spec defines the desired state of ProxyApp
	// +required
	Spec ProxyAppSpec `json:"spec"`

	// status defines the observed state of ProxyApp
	// +optional
	Status ProxyAppStatus `json:"status,omitempty,omitzero"`
}

// +kubebuilder:object:root=true

// ProxyAppList contains a list of ProxyApp.
type ProxyAppList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ProxyApp `json:"items"`
}
