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

package controller

import (
	"context"
	"errors"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	proxyv1alpha1 "github.com/andrei-indreies/ProxyApp/api/v1alpha1"
	traefikv1alpha1 "github.com/andrei-indreies/ProxyApp/internal/traefik/v1alpha1"
)

const (
	proxyAppFinalizer      = "proxy.drewspace.ro/finalizer"
	endpointSliceManagedBy = "proxyapp-operator"
)

// ProxyAppReconciler reconciles a ProxyApp object.
type ProxyAppReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
	Config   OperatorConfig
}

// +kubebuilder:rbac:groups=proxy.drewspace.ro,resources=proxyapps,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=proxy.drewspace.ro,resources=proxyapps/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=proxy.drewspace.ro,resources=proxyapps/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=traefik.io,resources=ingressroutes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=traefik.io,resources=middlewares,verbs=get;list;watch

// Reconcile reconciles the desired state of a ProxyApp against the cluster's
// Service, EndpointSlice, and Traefik IngressRoute resources.
func (r *ProxyAppReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var app proxyv1alpha1.ProxyApp
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !app.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, &app)
	}

	if !controllerutil.ContainsFinalizer(&app, proxyAppFinalizer) {
		patch := client.MergeFrom(app.DeepCopy())
		controllerutil.AddFinalizer(&app, proxyAppFinalizer)
		if err := r.Patch(ctx, &app, patch); err != nil {
			return ctrl.Result{}, err
		}
	}

	scheme := effectiveScheme(app.Spec.Target.Scheme)
	targetSummary := fmt.Sprintf("%s://%s:%d", scheme, app.Spec.Target.IP, app.Spec.Target.Port)
	originalStatus := app.Status.DeepCopy()

	resolved, err := ValidateAndResolve(r.Config, app.Spec.Type, app.Spec.Domain)
	if err != nil {
		reason := proxyv1alpha1.ReasonDomainInvalid
		if errors.Is(err, ErrTypeDisabled) {
			reason = proxyv1alpha1.ReasonTypeDisabled
		}
		log.Info("Type/domain validation failed", "domain", app.Spec.Domain, "type", app.Spec.Type, "reason", err.Error())
		if cleanupErr := r.cleanupOwnedResources(ctx, &app); cleanupErr != nil {
			r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to remove owned resources: %v", cleanupErr)
			return ctrl.Result{}, cleanupErr
		}
		return r.failWithStatus(ctx, &app, originalStatus, "", "", targetSummary, reason, err.Error())
	}

	domain := resolved.Domain
	entryPoint := resolved.EntryPoint

	winner, err := r.findDomainWinner(ctx, domain)
	if err != nil {
		r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to check domain conflicts: %v", err)
		return ctrl.Result{}, err
	}
	if winner != nil && (winner.Namespace != app.Namespace || winner.Name != app.Name) {
		msg := fmt.Sprintf("domain %q is already claimed by older ProxyApp %s/%s", domain, winner.Namespace, winner.Name)
		log.Info("Domain conflict detected", "domain", domain, "winner", winner.Namespace+"/"+winner.Name)
		if cleanupErr := r.cleanupOwnedResources(ctx, &app); cleanupErr != nil {
			r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to remove owned resources: %v", cleanupErr)
			return ctrl.Result{}, cleanupErr
		}
		return r.failWithStatus(ctx, &app, originalStatus, "", "", targetSummary, proxyv1alpha1.ReasonDomainConflict, msg)
	}

	if missingName, err := r.verifyMiddlewares(ctx, app.Namespace, app.Spec.Middlewares); err != nil {
		r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to verify middlewares: %v", err)
		return ctrl.Result{}, err
	} else if missingName != "" {
		msg := fmt.Sprintf("referenced Middleware %q not found in namespace %q", missingName, app.Namespace)
		log.Info("Referenced Middleware missing", "middleware", missingName, "namespace", app.Namespace)
		if cleanupErr := r.cleanupOwnedResources(ctx, &app); cleanupErr != nil {
			r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to remove owned resources: %v", cleanupErr)
			return ctrl.Result{}, cleanupErr
		}
		return r.failWithStatus(ctx, &app, originalStatus, "", "", targetSummary, proxyv1alpha1.ReasonMiddlewareNotFound, msg)
	}

	if err := r.reconcileService(ctx, &app, scheme); err != nil {
		r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to reconcile Service: %v", err)
		_, _ = r.updateStatusOnly(ctx, &app, originalStatus, entryPoint, "", targetSummary, metav1.ConditionFalse, proxyv1alpha1.ReasonReconcileError, err.Error())
		return ctrl.Result{}, err
	}

	if err := r.reconcileEndpointSlice(ctx, &app, scheme); err != nil {
		r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to reconcile EndpointSlice: %v", err)
		_, _ = r.updateStatusOnly(ctx, &app, originalStatus, entryPoint, "", targetSummary, metav1.ConditionFalse, proxyv1alpha1.ReasonReconcileError, err.Error())
		return ctrl.Result{}, err
	}

	if err := r.reconcileIngressRoute(ctx, &app, resolved, scheme); err != nil {
		r.recordWarning(&app, proxyv1alpha1.ReasonReconcileError, "Failed to reconcile IngressRoute: %v", err)
		_, _ = r.updateStatusOnly(ctx, &app, originalStatus, entryPoint, "", targetSummary, metav1.ConditionFalse, proxyv1alpha1.ReasonReconcileError, err.Error())
		return ctrl.Result{}, err
	}

	url := fmt.Sprintf("https://%s", domain)
	msg := fmt.Sprintf("Routed %s via entryPoint %s", domain, entryPoint)
	return r.updateStatusOnly(ctx, &app, originalStatus, entryPoint, url, targetSummary, metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled, msg)
}

func (r *ProxyAppReconciler) reconcileDelete(ctx context.Context, app *proxyv1alpha1.ProxyApp) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(app, proxyAppFinalizer) {
		return ctrl.Result{}, nil
	}

	if err := r.cleanupOwnedResources(ctx, app); err != nil {
		r.recordWarning(app, proxyv1alpha1.ReasonReconcileError, "Failed to clean up owned resources during deletion: %v", err)
		return ctrl.Result{}, err
	}

	patch := client.MergeFrom(app.DeepCopy())
	controllerutil.RemoveFinalizer(app, proxyAppFinalizer)
	if err := r.Patch(ctx, app, patch); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *ProxyAppReconciler) failWithStatus(
	ctx context.Context,
	app *proxyv1alpha1.ProxyApp,
	originalStatus *proxyv1alpha1.ProxyAppStatus,
	entryPoint, url, targetSummary, reason, msg string,
) (ctrl.Result, error) {
	r.recordWarning(app, reason, "%s", msg)
	return r.updateStatusOnly(ctx, app, originalStatus, entryPoint, url, targetSummary, metav1.ConditionFalse, reason, msg)
}

func (r *ProxyAppReconciler) updateStatusOnly(
	ctx context.Context,
	app *proxyv1alpha1.ProxyApp,
	originalStatus *proxyv1alpha1.ProxyAppStatus,
	entryPoint, url, targetSummary string,
	readyStatus metav1.ConditionStatus,
	reason, msg string,
) (ctrl.Result, error) {
	app.Status.ObservedGeneration = app.Generation
	app.Status.EntryPoint = entryPoint
	app.Status.URL = url
	app.Status.Target = targetSummary
	meta.SetStatusCondition(&app.Status.Conditions, metav1.Condition{
		Type:               proxyv1alpha1.ConditionReady,
		Status:             readyStatus,
		ObservedGeneration: app.Generation,
		Reason:             reason,
		Message:            msg,
	})

	if !equality.Semantic.DeepEqual(originalStatus, &app.Status) {
		if err := r.Status().Update(ctx, app); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{}, nil
}

func (r *ProxyAppReconciler) findDomainWinner(ctx context.Context, domain string) (*proxyv1alpha1.ProxyApp, error) {
	var list proxyv1alpha1.ProxyAppList
	if err := r.List(ctx, &list); err != nil {
		return nil, err
	}

	matching := make([]proxyv1alpha1.ProxyApp, 0, len(list.Items))
	for i := range list.Items {
		item := list.Items[i]
		if !item.DeletionTimestamp.IsZero() {
			continue
		}
		// Only ProxyApps whose domain is valid for their own enabled type hold a claim.
		res, err := ValidateAndResolve(r.Config, item.Spec.Type, item.Spec.Domain)
		if err != nil || res.Domain != domain {
			continue
		}
		matching = append(matching, item)
	}
	if len(matching) == 0 {
		return nil, nil
	}

	sort.Slice(matching, func(i, j int) bool {
		ti := matching[i].CreationTimestamp.Time
		tj := matching[j].CreationTimestamp.Time
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		ki := matching[i].Namespace + "/" + matching[i].Name
		kj := matching[j].Namespace + "/" + matching[j].Name
		return ki < kj
	})

	winner := matching[0]
	return &winner, nil
}

func (r *ProxyAppReconciler) verifyMiddlewares(ctx context.Context, namespace string, refs []proxyv1alpha1.MiddlewareRef) (string, error) {
	for _, ref := range refs {
		var mw traefikv1alpha1.Middleware
		err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &mw)
		if apierrors.IsNotFound(err) {
			return ref.Name, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", nil
}

func (r *ProxyAppReconciler) reconcileService(ctx context.Context, app *proxyv1alpha1.ProxyApp, scheme string) error {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      app.Name,
			Namespace: app.Namespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		if err := ensureNotForeign(svc, app); err != nil {
			return err
		}
		// Do not copy ProxyApp labels/annotations (e.g. Argo CD tracking metadata).
		svc.Labels = nil
		svc.Annotations = nil

		if err := ctrl.SetControllerReference(app, svc, r.Scheme); err != nil {
			return err
		}

		svc.Spec.Type = corev1.ServiceTypeClusterIP
		svc.Spec.Selector = nil
		svc.Spec.Ports = []corev1.ServicePort{
			{
				Name:       scheme,
				Protocol:   corev1.ProtocolTCP,
				Port:       app.Spec.Target.Port,
				TargetPort: intstr.FromInt32(app.Spec.Target.Port),
			},
		}
		return nil
	})
	return err
}

func (r *ProxyAppReconciler) reconcileEndpointSlice(ctx context.Context, app *proxyv1alpha1.ProxyApp, scheme string) error {
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      app.Name,
			Namespace: app.Namespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, slice, func() error {
		if err := ensureNotForeign(slice, app); err != nil {
			return err
		}
		slice.Labels = map[string]string{
			discoveryv1.LabelServiceName: app.Name,
			discoveryv1.LabelManagedBy:   endpointSliceManagedBy,
		}
		slice.Annotations = nil

		if err := ctrl.SetControllerReference(app, slice, r.Scheme); err != nil {
			return err
		}

		slice.AddressType = discoveryv1.AddressTypeIPv4
		slice.Endpoints = []discoveryv1.Endpoint{
			{
				Addresses: []string{app.Spec.Target.IP},
				Conditions: discoveryv1.EndpointConditions{
					Ready: ptr.To(true),
				},
			},
		}
		slice.Ports = []discoveryv1.EndpointPort{
			{
				Name:     ptr.To(scheme),
				Port:     ptr.To(app.Spec.Target.Port),
				Protocol: ptr.To(corev1.ProtocolTCP),
			},
		}
		return nil
	})
	return err
}

func (r *ProxyAppReconciler) reconcileIngressRoute(ctx context.Context, app *proxyv1alpha1.ProxyApp, resolved ResolvedRoute, scheme string) error {
	ir := &traefikv1alpha1.IngressRoute{
		ObjectMeta: metav1.ObjectMeta{
			Name:      app.Name,
			Namespace: app.Namespace,
		},
	}

	middlewares := make([]traefikv1alpha1.MiddlewareRef, 0, len(app.Spec.Middlewares))
	for _, m := range app.Spec.Middlewares {
		middlewares = append(middlewares, traefikv1alpha1.MiddlewareRef{
			Name:      m.Name,
			Namespace: app.Namespace,
		})
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, ir, func() error {
		if err := ensureNotForeign(ir, app); err != nil {
			return err
		}
		ir.Labels = nil
		ir.Annotations = nil

		if err := ctrl.SetControllerReference(app, ir, r.Scheme); err != nil {
			return err
		}

		var desiredTLS *traefikv1alpha1.TLS
		if resolved.TLS != nil {
			desiredTLS = new(traefikv1alpha1.TLS)
			resolved.TLS.DeepCopyInto(desiredTLS)
		}

		ir.Spec = traefikv1alpha1.IngressRouteSpec{
			EntryPoints: []string{resolved.EntryPoint},
			Routes: []traefikv1alpha1.Route{
				{
					Kind:        "Rule",
					Match:       fmt.Sprintf("Host(`%s`)", resolved.Domain),
					Middlewares: middlewares,
					Services: []traefikv1alpha1.Service{
						{
							Kind:           "Service",
							Name:           app.Name,
							Namespace:      app.Namespace,
							PassHostHeader: ptr.To(true),
							Port:           intstr.FromInt32(app.Spec.Target.Port),
							Scheme:         scheme,
						},
					},
				},
			},
			TLS: desiredTLS,
		}
		return nil
	})
	return err
}

// cleanupOwnedResources deletes the IngressRoute first (so no route is left
// pointing anywhere), then the EndpointSlice and Service. Objects that are not
// controlled by this ProxyApp are never touched.
func (r *ProxyAppReconciler) cleanupOwnedResources(ctx context.Context, app *proxyv1alpha1.ProxyApp) error {
	objs := []client.Object{
		&traefikv1alpha1.IngressRoute{},
		&discoveryv1.EndpointSlice{},
		&corev1.Service{},
	}
	key := client.ObjectKey{Namespace: app.Namespace, Name: app.Name}
	for _, obj := range objs {
		if err := r.Get(ctx, key, obj); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return err
		}
		if !metav1.IsControlledBy(obj, app) {
			continue
		}
		if err := client.IgnoreNotFound(r.Delete(ctx, obj)); err != nil {
			return err
		}
	}
	return nil
}

// ensureNotForeign refuses to adopt an existing object that this ProxyApp does not control.
func ensureNotForeign(obj client.Object, app *proxyv1alpha1.ProxyApp) error {
	if obj.GetResourceVersion() == "" {
		return nil // being created
	}
	if !metav1.IsControlledBy(obj, app) {
		return fmt.Errorf("%T %s/%s already exists and is not managed by this ProxyApp", obj, obj.GetNamespace(), obj.GetName())
	}
	return nil
}

func (r *ProxyAppReconciler) recordWarning(app *proxyv1alpha1.ProxyApp, reason, format string, args ...any) {
	if r.Recorder != nil {
		r.Recorder.Eventf(app, nil, corev1.EventTypeWarning, reason, "Reconcile", format, args...)
	}
}

func effectiveScheme(scheme string) string {
	if scheme == proxyv1alpha1.SchemeHTTPS {
		return proxyv1alpha1.SchemeHTTPS
	}
	return proxyv1alpha1.SchemeHTTP
}

// SetupWithManager sets up the controller with the Manager.
func (r *ProxyAppReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Recorder == nil {
		r.Recorder = mgr.GetEventRecorder("proxyapp-controller")
	}

	return ctrl.NewControllerManagedBy(mgr).
		For(&proxyv1alpha1.ProxyApp{}).
		Owns(&corev1.Service{}).
		Owns(&discoveryv1.EndpointSlice{}).
		Owns(&traefikv1alpha1.IngressRoute{}).
		Watches(&traefikv1alpha1.Middleware{}, handler.EnqueueRequestsFromMapFunc(r.requestsForMiddleware)).
		Watches(&proxyv1alpha1.ProxyApp{}, handler.Funcs{
			CreateFunc: func(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				if app, ok := e.Object.(*proxyv1alpha1.ProxyApp); ok {
					r.enqueueDomainPeers(ctx, q, app, normalizeDomain(app.Spec.Domain))
				}
			},
			UpdateFunc: func(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				oldApp, okOld := e.ObjectOld.(*proxyv1alpha1.ProxyApp)
				newApp, okNew := e.ObjectNew.(*proxyv1alpha1.ProxyApp)
				if !okOld || !okNew {
					return
				}
				oldDomain := normalizeDomain(oldApp.Spec.Domain)
				newDomain := normalizeDomain(newApp.Spec.Domain)
				if oldDomain != newDomain || oldApp.Spec.Type != newApp.Spec.Type ||
					oldApp.DeletionTimestamp.IsZero() != newApp.DeletionTimestamp.IsZero() {
					r.enqueueDomainPeers(ctx, q, newApp, oldDomain, newDomain)
				}
			},
			DeleteFunc: func(ctx context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
				if app, ok := e.Object.(*proxyv1alpha1.ProxyApp); ok {
					r.enqueueDomainPeers(ctx, q, app, normalizeDomain(app.Spec.Domain))
				}
			},
		}).
		Named("proxyapp").
		Complete(r)
}

func (r *ProxyAppReconciler) requestsForMiddleware(ctx context.Context, obj client.Object) []reconcile.Request {
	var list proxyv1alpha1.ProxyAppList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}

	var reqs []reconcile.Request
	for i := range list.Items {
		app := &list.Items[i]
		for _, ref := range app.Spec.Middlewares {
			if ref.Name == obj.GetName() {
				reqs = append(reqs, reconcile.Request{
					NamespacedName: types.NamespacedName{
						Namespace: app.Namespace,
						Name:      app.Name,
					},
				})
				break
			}
		}
	}
	return reqs
}

func (r *ProxyAppReconciler) enqueueDomainPeers(ctx context.Context, q workqueue.TypedRateLimitingInterface[reconcile.Request], source *proxyv1alpha1.ProxyApp, domains ...string) {
	domainSet := make(map[string]struct{}, len(domains))
	for _, d := range domains {
		if d != "" {
			domainSet[d] = struct{}{}
		}
	}
	if len(domainSet) == 0 {
		return
	}

	var list proxyv1alpha1.ProxyAppList
	if err := r.List(ctx, &list); err != nil {
		return
	}

	for i := range list.Items {
		peer := &list.Items[i]
		if peer.Namespace == source.Namespace && peer.Name == source.Name {
			continue
		}
		if _, match := domainSet[normalizeDomain(peer.Spec.Domain)]; match {
			q.Add(reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: peer.Namespace,
					Name:      peer.Name,
				},
			})
		}
	}
}
