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

// Package v1alpha1 contains minimal typed definitions for traefik.io/v1alpha1
// IngressRoute and Middleware resources used by the ProxyApp operator.
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// GroupVersion is group version used to register Traefik objects.
var GroupVersion = schema.GroupVersion{Group: "traefik.io", Version: "v1alpha1"}

// SchemeBuilder is used to add Traefik types to a runtime.Scheme.
var SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

// AddToScheme adds Traefik types to the given scheme.
var AddToScheme = SchemeBuilder.AddToScheme

func addKnownTypes(scheme *runtime.Scheme) error {
	scheme.AddKnownTypes(GroupVersion,
		&IngressRoute{},
		&IngressRouteList{},
		&Middleware{},
		&MiddlewareList{},
	)
	metav1.AddToGroupVersion(scheme, GroupVersion)
	return nil
}

// IngressRoute is the CRD implementation of a Traefik HTTP Router.
type IngressRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec IngressRouteSpec `json:"spec"`
}

// IngressRouteList contains a list of IngressRoute.
type IngressRouteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IngressRoute `json:"items"`
}

// IngressRouteSpec defines the desired state of IngressRoute.
type IngressRouteSpec struct {
	EntryPoints []string `json:"entryPoints,omitempty"`
	Routes      []Route  `json:"routes"`
	TLS         *TLS     `json:"tls,omitempty"`
}

// Route holds the HTTP route configuration.
type Route struct {
	Kind        string          `json:"kind"`
	Match       string          `json:"match"`
	Middlewares []MiddlewareRef `json:"middlewares,omitempty"`
	Priority    int             `json:"priority,omitempty"`
	Services    []Service       `json:"services,omitempty"`
	Syntax      string          `json:"syntax,omitempty"`
}

// MiddlewareRef is a reference to a Middleware resource.
type MiddlewareRef struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// Service defines an upstream HTTP service to proxy traffic to.
type Service struct {
	Kind             string             `json:"kind,omitempty"`
	Name             string             `json:"name"`
	Namespace        string             `json:"namespace,omitempty"`
	PassHostHeader   *bool              `json:"passHostHeader,omitempty"`
	Port             intstr.IntOrString `json:"port,omitempty"`
	Scheme           string             `json:"scheme,omitempty"`
	ServersTransport string             `json:"serversTransport,omitempty"`
}

// TLS defines the TLS configuration on an IngressRoute.
type TLS struct {
	CertResolver string   `json:"certResolver,omitempty"`
	Domains      []Domain `json:"domains,omitempty"`
	SecretName   string   `json:"secretName,omitempty"`
}

// Domain holds a main domain name and optional SANs for TLS certificates.
type Domain struct {
	Main string   `json:"main,omitempty"`
	SANs []string `json:"sans,omitempty"`
}

// Middleware is the CRD implementation of a Traefik Middleware.
type Middleware struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec map[string]any `json:"spec,omitempty"`
}

// MiddlewareList contains a list of Middleware.
type MiddlewareList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Middleware `json:"items"`
}

// DeepCopyInto copies the receiver into out.
func (in *IngressRoute) DeepCopyInto(out *IngressRoute) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	in.Spec.DeepCopyInto(&out.Spec)
}

// DeepCopy creates a deep copy of IngressRoute.
func (in *IngressRoute) DeepCopy() *IngressRoute {
	if in == nil {
		return nil
	}
	out := new(IngressRoute)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *IngressRoute) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// DeepCopyInto copies IngressRouteList into out.
func (in *IngressRouteList) DeepCopyInto(out *IngressRouteList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]IngressRoute, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy creates a deep copy of IngressRouteList.
func (in *IngressRouteList) DeepCopy() *IngressRouteList {
	if in == nil {
		return nil
	}
	out := new(IngressRouteList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *IngressRouteList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// DeepCopyInto copies IngressRouteSpec into out.
func (in *IngressRouteSpec) DeepCopyInto(out *IngressRouteSpec) {
	*out = *in
	if in.EntryPoints != nil {
		out.EntryPoints = make([]string, len(in.EntryPoints))
		copy(out.EntryPoints, in.EntryPoints)
	}
	if in.Routes != nil {
		out.Routes = make([]Route, len(in.Routes))
		for i := range in.Routes {
			in.Routes[i].DeepCopyInto(&out.Routes[i])
		}
	}
	if in.TLS != nil {
		out.TLS = new(TLS)
		in.TLS.DeepCopyInto(out.TLS)
	}
}

// DeepCopyInto copies TLS into out.
func (in *TLS) DeepCopyInto(out *TLS) {
	*out = *in
	if in.Domains != nil {
		out.Domains = make([]Domain, len(in.Domains))
		for i := range in.Domains {
			out.Domains[i].Main = in.Domains[i].Main
			if in.Domains[i].SANs != nil {
				out.Domains[i].SANs = make([]string, len(in.Domains[i].SANs))
				copy(out.Domains[i].SANs, in.Domains[i].SANs)
			}
		}
	}
}

// DeepCopyInto copies Route into out.
func (in *Route) DeepCopyInto(out *Route) {
	*out = *in
	if in.Middlewares != nil {
		out.Middlewares = make([]MiddlewareRef, len(in.Middlewares))
		copy(out.Middlewares, in.Middlewares)
	}
	if in.Services != nil {
		out.Services = make([]Service, len(in.Services))
		for i := range in.Services {
			in.Services[i].DeepCopyInto(&out.Services[i])
		}
	}
}

// DeepCopyInto copies Service into out.
func (in *Service) DeepCopyInto(out *Service) {
	*out = *in
	if in.PassHostHeader != nil {
		v := *in.PassHostHeader
		out.PassHostHeader = &v
	}
}

// DeepCopyInto copies Middleware into out.
func (in *Middleware) DeepCopyInto(out *Middleware) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ObjectMeta.DeepCopyInto(&out.ObjectMeta)
	if in.Spec != nil {
		out.Spec = runtime.DeepCopyJSON(in.Spec)
	}
}

// DeepCopy creates a deep copy of Middleware.
func (in *Middleware) DeepCopy() *Middleware {
	if in == nil {
		return nil
	}
	out := new(Middleware)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *Middleware) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}

// DeepCopyInto copies MiddlewareList into out.
func (in *MiddlewareList) DeepCopyInto(out *MiddlewareList) {
	*out = *in
	out.TypeMeta = in.TypeMeta
	in.ListMeta.DeepCopyInto(&out.ListMeta)
	if in.Items != nil {
		out.Items = make([]Middleware, len(in.Items))
		for i := range in.Items {
			in.Items[i].DeepCopyInto(&out.Items[i])
		}
	}
}

// DeepCopy creates a deep copy of MiddlewareList.
func (in *MiddlewareList) DeepCopy() *MiddlewareList {
	if in == nil {
		return nil
	}
	out := new(MiddlewareList)
	in.DeepCopyInto(out)
	return out
}

// DeepCopyObject implements runtime.Object.
func (in *MiddlewareList) DeepCopyObject() runtime.Object {
	if c := in.DeepCopy(); c != nil {
		return c
	}
	return nil
}
