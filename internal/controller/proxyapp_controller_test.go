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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	proxyv1alpha1 "github.com/andrei-indreies/ProxyApp/api/v1alpha1"
	traefikv1alpha1 "github.com/andrei-indreies/ProxyApp/internal/traefik/v1alpha1"
)

const (
	timeout  = 15 * time.Second
	interval = 200 * time.Millisecond
)

func newNamespace() string {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test-" + rand.String(6)}}
	Expect(k8sClient.Create(ctx, ns)).To(Succeed())
	return ns.Name
}

func newApp(ns, name string, typ proxyv1alpha1.ProxyAppType, domain, ip string, port int32, scheme string) *proxyv1alpha1.ProxyApp {
	return &proxyv1alpha1.ProxyApp{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: proxyv1alpha1.ProxyAppSpec{
			Type:   typ,
			Domain: domain,
			Target: proxyv1alpha1.ProxyAppTarget{IP: ip, Port: port, Scheme: scheme},
		},
	}
}

func key(ns, name string) types.NamespacedName {
	return types.NamespacedName{Namespace: ns, Name: name}
}

// uniq returns a unique single-label host under suffix so tests never collide
// through the cluster-wide domain conflict rule.
func uniq(suffix string) string { return "h" + rand.String(8) + "." + suffix }

func readyCondition(ns, name string) func(g Gomega) *metav1.Condition {
	return func(g Gomega) *metav1.Condition {
		var app proxyv1alpha1.ProxyApp
		g.Expect(k8sClient.Get(ctx, key(ns, name), &app)).To(Succeed())
		c := meta.FindStatusCondition(app.Status.Conditions, proxyv1alpha1.ConditionReady)
		g.Expect(c).NotTo(BeNil())
		g.Expect(c.ObservedGeneration).To(Equal(app.Generation))
		return c
	}
}

func expectReady(ns, name string, status metav1.ConditionStatus, reason string) {
	EventuallyWithOffset(1, func(g Gomega) {
		c := readyCondition(ns, name)(g)
		g.Expect(c.Status).To(Equal(status))
		g.Expect(c.Reason).To(Equal(reason))
	}, timeout, interval).Should(Succeed())
}

func getIngressRoute(ns, name string) func(g Gomega) *traefikv1alpha1.IngressRoute {
	return func(g Gomega) *traefikv1alpha1.IngressRoute {
		var ir traefikv1alpha1.IngressRoute
		g.Expect(k8sClient.Get(ctx, key(ns, name), &ir)).To(Succeed())
		return &ir
	}
}

func expectGone(obj client.Object, ns, name string) {
	EventuallyWithOffset(1, func() bool {
		return apierrors.IsNotFound(k8sClient.Get(ctx, key(ns, name), obj))
	}, timeout, interval).Should(BeTrue(), "%T %s/%s should not exist", obj, ns, name)
}

func expectNoRouteOrResources(ns, name string) {
	expectGone(&traefikv1alpha1.IngressRoute{}, ns, name)
	expectGone(&discoveryv1.EndpointSlice{}, ns, name)
	expectGone(&corev1.Service{}, ns, name)
}

func createMiddleware(ns, name string) {
	mw := &traefikv1alpha1.Middleware{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       map[string]any{"headers": map[string]any{"customRequestHeaders": map[string]any{"X-Test": "1"}}},
	}
	Expect(k8sClient.Create(ctx, mw)).To(Succeed())
}

var _ = Describe("ProxyApp controller", func() {

	DescribeTable("creates Service, EndpointSlice and IngressRoute for each type and scheme",
		func(typ proxyv1alpha1.ProxyAppType, domain, scheme, wantEP, wantScheme string, port int32) {
			ns := newNamespace()
			app := newApp(ns, "app", typ, domain, "192.168.1.50", port, scheme)
			app.Labels = map[string]string{"app.kubernetes.io/instance": "argocd-app"}
			app.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "x:y/z"}
			Expect(k8sClient.Create(ctx, app)).To(Succeed())

			expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

			var got proxyv1alpha1.ProxyApp
			Expect(k8sClient.Get(ctx, key(ns, "app"), &got)).To(Succeed())
			Expect(got.Status.EntryPoint).To(Equal(wantEP))
			Expect(got.Status.URL).To(Equal("https://" + domain))
			Expect(got.Status.Target).To(Equal(fmt.Sprintf("%s://192.168.1.50:%d", wantScheme, port)))

			By("Service: ClusterIP, no selector, one named port")
			var svc corev1.Service
			Expect(k8sClient.Get(ctx, key(ns, "app"), &svc)).To(Succeed())
			Expect(svc.Spec.Type).To(Equal(corev1.ServiceTypeClusterIP))
			Expect(svc.Spec.Selector).To(BeEmpty())
			Expect(svc.Spec.Ports).To(HaveLen(1))
			Expect(svc.Spec.Ports[0].Name).To(Equal(wantScheme))
			Expect(svc.Spec.Ports[0].Port).To(Equal(port))
			Expect(metav1.IsControlledBy(&svc, &got)).To(BeTrue())
			Expect(svc.Labels).NotTo(HaveKey("app.kubernetes.io/instance"))
			Expect(svc.Annotations).NotTo(HaveKey("argocd.argoproj.io/tracking-id"))

			By("EndpointSlice: labels, IPv4, ready, matching port name")
			var eps discoveryv1.EndpointSlice
			Expect(k8sClient.Get(ctx, key(ns, "app"), &eps)).To(Succeed())
			Expect(eps.Labels).To(Equal(map[string]string{
				"kubernetes.io/service-name":             "app",
				"endpointslice.kubernetes.io/managed-by": "proxyapp-operator",
			}))
			Expect(eps.AddressType).To(Equal(discoveryv1.AddressTypeIPv4))
			Expect(eps.Endpoints).To(HaveLen(1))
			Expect(eps.Endpoints[0].Addresses).To(Equal([]string{"192.168.1.50"}))
			Expect(*eps.Endpoints[0].Conditions.Ready).To(BeTrue())
			Expect(eps.Ports).To(HaveLen(1))
			Expect(*eps.Ports[0].Name).To(Equal(svc.Spec.Ports[0].Name))
			Expect(*eps.Ports[0].Port).To(Equal(port))
			Expect(metav1.IsControlledBy(&eps, &got)).To(BeTrue())

			By("IngressRoute: single entryPoint, Host rule, no TLS when tls.mode=none, no ServersTransport")
			ir := getIngressRoute(ns, "app")(Default)
			Expect(ir.Spec.EntryPoints).To(Equal([]string{wantEP}))
			Expect(ir.Spec.TLS).To(BeNil())
			Expect(ir.Spec.Routes).To(HaveLen(1))
			r := ir.Spec.Routes[0]
			Expect(r.Kind).To(Equal("Rule"))
			Expect(r.Match).To(Equal(fmt.Sprintf("Host(`%s`)", domain)))
			Expect(r.Middlewares).To(BeEmpty())
			Expect(r.Services).To(HaveLen(1))
			s := r.Services[0]
			Expect(s.Kind).To(Equal("Service"))
			Expect(s.Name).To(Equal("app"))
			Expect(s.Namespace).To(Equal(ns))
			Expect(*s.PassHostHeader).To(BeTrue())
			Expect(s.Port).To(Equal(intstr.FromInt32(port)))
			Expect(s.Scheme).To(Equal(wantScheme))
			Expect(s.ServersTransport).To(BeEmpty())
			Expect(ir.Labels).NotTo(HaveKey("app.kubernetes.io/instance"))
			Expect(metav1.IsControlledBy(ir, &got)).To(BeTrue())
		},
		Entry("public http (default scheme)", proxyv1alpha1.ProxyAppTypePublic, "blog.example.com", "", "websecure", "http", int32(8080)),
		Entry("public https", proxyv1alpha1.ProxyAppTypePublic, "shop.example.com", "https", "websecure", "https", int32(443)),
		Entry("private http", proxyv1alpha1.ProxyAppTypePrivate, "nas.private.example.com", "http", "wss-priv", "http", int32(80)),
		Entry("private https", proxyv1alpha1.ProxyAppTypePrivate, "truenas.private.example.com", "https", "wss-priv", "https", int32(443)),
		Entry("internal http", proxyv1alpha1.ProxyAppTypeInternal, "grafana.internal.example.com", "http", "wss-int", "http", int32(3000)),
		Entry("internal https", proxyv1alpha1.ProxyAppTypeInternal, "portainer.internal.example.com", "https", "wss-int", "https", int32(9443)),
	)

	It("renders IngressRoute TLS for certResolver and secretName modes and rejects disabled types", Serial, func() {
		origCfg := testReconciler.Config
		DeferCleanup(func() {
			testReconciler.Config = origCfg
		})

		customCfg := suiteOperatorConfig()
		customCfg.Types.Public.TLS = TypeTLSConfig{
			Mode:         TLSModeCertResolver,
			CertResolver: "letsencrypt",
			Domains: []TLSDomain{
				{Main: "*.example.com", SANs: []string{"example.com"}},
			},
		}
		customCfg.Types.Private.TLS = TypeTLSConfig{
			Mode:       TLSModeSecretName,
			SecretName: "private-wildcard-tls",
		}
		customCfg.Types.Internal.Enabled = ptr.To(false)
		Expect(customCfg.NormalizeAndValidate()).To(Succeed())
		testReconciler.Config = customCfg

		ns := newNamespace()

		By("verifying certResolver TLS with wildcard domains on public ProxyApp")
		pubDomain := uniq("example.com")
		Expect(k8sClient.Create(ctx, newApp(ns, "pub", proxyv1alpha1.ProxyAppTypePublic, pubDomain, "192.168.1.50", 8080, "http"))).To(Succeed())
		expectReady(ns, "pub", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
		pubIR := getIngressRoute(ns, "pub")(Default)
		Expect(pubIR.Spec.TLS).To(Equal(&traefikv1alpha1.TLS{
			CertResolver: "letsencrypt",
			Domains:      []traefikv1alpha1.Domain{{Main: "*.example.com", SANs: []string{"example.com"}}},
		}))

		By("verifying secretName TLS on private ProxyApp and reverting manual TLS tampering")
		privDomain := uniq("private.example.com")
		Expect(k8sClient.Create(ctx, newApp(ns, "priv", proxyv1alpha1.ProxyAppTypePrivate, privDomain, "192.168.1.51", 443, "https"))).To(Succeed())
		expectReady(ns, "priv", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
		privIR := getIngressRoute(ns, "priv")(Default)
		Expect(privIR.Spec.TLS).To(Equal(&traefikv1alpha1.TLS{
			SecretName: "private-wildcard-tls",
		}))

		privIR.Spec.TLS = nil
		Expect(k8sClient.Update(ctx, privIR)).To(Succeed())
		Eventually(func(g Gomega) {
			ir := getIngressRoute(ns, "priv")(g)
			g.Expect(ir.Spec.TLS).To(Equal(&traefikv1alpha1.TLS{SecretName: "private-wildcard-tls"}))
		}, timeout, interval).Should(Succeed())

		By("verifying disabled type gets Ready=False with ReasonTypeDisabled and no route")
		intDomain := uniq("internal.example.com")
		Expect(k8sClient.Create(ctx, newApp(ns, "disabled", proxyv1alpha1.ProxyAppTypeInternal, intDomain, "192.168.1.52", 9443, "https"))).To(Succeed())
		expectReady(ns, "disabled", metav1.ConditionFalse, proxyv1alpha1.ReasonTypeDisabled)
		expectNoRouteOrResources(ns, "disabled")
	})

	It("propagates spec updates and reverts manual edits", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, newApp(ns, "app", proxyv1alpha1.ProxyAppTypePrivate,
			uniq("private.example.com"), "192.168.1.50", 80, "http"))).To(Succeed())
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		By("updating IP, port and scheme")
		var app proxyv1alpha1.ProxyApp
		Expect(k8sClient.Get(ctx, key(ns, "app"), &app)).To(Succeed())
		app.Spec.Target = proxyv1alpha1.ProxyAppTarget{IP: "192.168.1.60", Port: 443, Scheme: "https"}
		Expect(k8sClient.Update(ctx, &app)).To(Succeed())

		Eventually(func(g Gomega) {
			ir := getIngressRoute(ns, "app")(g)
			g.Expect(ir.Spec.Routes[0].Services[0].Scheme).To(Equal("https"))
			g.Expect(ir.Spec.Routes[0].Services[0].Port).To(Equal(intstr.FromInt32(443)))
			var eps discoveryv1.EndpointSlice
			g.Expect(k8sClient.Get(ctx, key(ns, "app"), &eps)).To(Succeed())
			g.Expect(eps.Endpoints[0].Addresses).To(Equal([]string{"192.168.1.60"}))
			g.Expect(*eps.Ports[0].Name).To(Equal("https"))
			var svc corev1.Service
			g.Expect(k8sClient.Get(ctx, key(ns, "app"), &svc)).To(Succeed())
			g.Expect(svc.Spec.Ports[0].Name).To(Equal("https"))
			g.Expect(svc.Spec.Ports[0].Port).To(Equal(int32(443)))
		}, timeout, interval).Should(Succeed())
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		By("changing the domain")
		newDomain := uniq("private.example.com")
		Expect(k8sClient.Get(ctx, key(ns, "app"), &app)).To(Succeed())
		app.Spec.Domain = newDomain
		Expect(k8sClient.Update(ctx, &app)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(getIngressRoute(ns, "app")(g).Spec.Routes[0].Match).To(Equal(fmt.Sprintf("Host(`%s`)", newDomain)))
		}, timeout, interval).Should(Succeed())

		By("manually exposing the IngressRoute on websecure and adding TLS")
		ir := getIngressRoute(ns, "app")(Default)
		ir.Spec.EntryPoints = []string{"websecure", "wss-priv"}
		ir.Spec.TLS = &traefikv1alpha1.TLS{CertResolver: "le"}
		Expect(k8sClient.Update(ctx, ir)).To(Succeed())
		Eventually(func(g Gomega) {
			ir := getIngressRoute(ns, "app")(g)
			g.Expect(ir.Spec.EntryPoints).To(Equal([]string{"wss-priv"}))
			g.Expect(ir.Spec.TLS).To(BeNil())
		}, timeout, interval).Should(Succeed())

		By("manually changing the EndpointSlice address")
		var eps discoveryv1.EndpointSlice
		Expect(k8sClient.Get(ctx, key(ns, "app"), &eps)).To(Succeed())
		eps.Endpoints[0].Addresses = []string{"10.0.0.99"}
		Expect(k8sClient.Update(ctx, &eps)).To(Succeed())
		Eventually(func(g Gomega) {
			var e discoveryv1.EndpointSlice
			g.Expect(k8sClient.Get(ctx, key(ns, "app"), &e)).To(Succeed())
			g.Expect(e.Endpoints[0].Addresses).To(Equal([]string{"192.168.1.60"}))
		}, timeout, interval).Should(Succeed())

		By("manually deleting the Service")
		var svc corev1.Service
		Expect(k8sClient.Get(ctx, key(ns, "app"), &svc)).To(Succeed())
		oldUID := svc.UID
		Expect(k8sClient.Delete(ctx, &svc)).To(Succeed())
		Eventually(func(g Gomega) {
			var s corev1.Service
			g.Expect(k8sClient.Get(ctx, key(ns, "app"), &s)).To(Succeed())
			g.Expect(s.UID).NotTo(Equal(oldUID))
		}, timeout, interval).Should(Succeed())
	})

	It("removes all resources when the ProxyApp is deleted", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, newApp(ns, "app", proxyv1alpha1.ProxyAppTypeInternal,
			uniq("internal.example.com"), "192.168.1.51", 9443, "https"))).To(Succeed())
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		var app proxyv1alpha1.ProxyApp
		Expect(k8sClient.Get(ctx, key(ns, "app"), &app)).To(Succeed())
		Expect(k8sClient.Delete(ctx, &app)).To(Succeed())

		expectNoRouteOrResources(ns, "app")
		expectGone(&proxyv1alpha1.ProxyApp{}, ns, "app")
	})

	DescribeTable("rejects domains that break the type rule",
		func(typ proxyv1alpha1.ProxyAppType, domain string) {
			ns := newNamespace()
			Expect(k8sClient.Create(ctx, newApp(ns, "bad", typ, domain, "192.168.1.50", 80, ""))).To(Succeed())
			expectReady(ns, "bad", metav1.ConditionFalse, proxyv1alpha1.ReasonDomainInvalid)
			Consistently(func() bool {
				return apierrors.IsNotFound(k8sClient.Get(ctx, key(ns, "bad"), &traefikv1alpha1.IngressRoute{}))
			}, 2*time.Second, interval).Should(BeTrue())
			var app proxyv1alpha1.ProxyApp
			Expect(k8sClient.Get(ctx, key(ns, "bad"), &app)).To(Succeed())
			Expect(app.Status.EntryPoint).To(BeEmpty())
			Expect(app.Status.URL).To(BeEmpty())
		},
		Entry("public under private", proxyv1alpha1.ProxyAppTypePublic, "x.private.example.com"),
		Entry("public under internal", proxyv1alpha1.ProxyAppTypePublic, "x.internal.example.com"),
		Entry("public foreign domain", proxyv1alpha1.ProxyAppTypePublic, "other.org"),
		Entry("private two labels", proxyv1alpha1.ProxyAppTypePrivate, "a.b.private.example.com"),
		Entry("private on public suffix", proxyv1alpha1.ProxyAppTypePrivate, "nas.example.com"),
		Entry("internal on private suffix", proxyv1alpha1.ProxyAppTypeInternal, "x.private.example.com"),
	)

	It("removes an existing route when the domain becomes invalid and restores it when fixed", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, newApp(ns, "app", proxyv1alpha1.ProxyAppTypePrivate,
			uniq("private.example.com"), "192.168.1.50", 80, ""))).To(Succeed())
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		By("switching type to public while keeping a private domain")
		var app proxyv1alpha1.ProxyApp
		Expect(k8sClient.Get(ctx, key(ns, "app"), &app)).To(Succeed())
		app.Spec.Type = proxyv1alpha1.ProxyAppTypePublic
		Expect(k8sClient.Update(ctx, &app)).To(Succeed())
		expectReady(ns, "app", metav1.ConditionFalse, proxyv1alpha1.ReasonDomainInvalid)
		expectNoRouteOrResources(ns, "app")

		By("switching back to private")
		Expect(k8sClient.Get(ctx, key(ns, "app"), &app)).To(Succeed())
		app.Spec.Type = proxyv1alpha1.ProxyAppTypePrivate
		Expect(k8sClient.Update(ctx, &app)).To(Succeed())
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
		Eventually(func(g Gomega) {
			g.Expect(getIngressRoute(ns, "app")(g).Spec.EntryPoints).To(Equal([]string{"wss-priv"}))
		}, timeout, interval).Should(Succeed())
	})

	It("lets the oldest ProxyApp win a domain across namespaces and hands over on deletion", func() {
		nsA, nsB := newNamespace(), newNamespace()
		domain := uniq("internal.example.com")
		Expect(k8sClient.Create(ctx, newApp(nsA, "first", proxyv1alpha1.ProxyAppTypeInternal, domain, "192.168.1.10", 80, ""))).To(Succeed())
		expectReady(nsA, "first", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		// creationTimestamp has one-second resolution.
		time.Sleep(1100 * time.Millisecond)
		Expect(k8sClient.Create(ctx, newApp(nsB, "second", proxyv1alpha1.ProxyAppTypeInternal, domain, "192.168.1.20", 80, ""))).To(Succeed())
		expectReady(nsB, "second", metav1.ConditionFalse, proxyv1alpha1.ReasonDomainConflict)
		expectNoRouteOrResources(nsB, "second")
		expectReady(nsA, "first", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)

		By("deleting the winner")
		Expect(k8sClient.Delete(ctx, &proxyv1alpha1.ProxyApp{ObjectMeta: metav1.ObjectMeta{Name: "first", Namespace: nsA}})).To(Succeed())
		expectReady(nsB, "second", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
		Eventually(func(g Gomega) {
			g.Expect(getIngressRoute(nsB, "second")(g).Spec.Routes[0].Match).To(Equal(fmt.Sprintf("Host(`%s`)", domain)))
		}, timeout, interval).Should(Succeed())
	})

	It("does not let an older ProxyApp with an invalid domain block a valid one", func() {
		nsA, nsB := newNamespace(), newNamespace()
		domain := uniq("private.example.com")
		// Public type with a private domain: invalid, so it holds no claim.
		Expect(k8sClient.Create(ctx, newApp(nsA, "invalid", proxyv1alpha1.ProxyAppTypePublic, domain, "192.168.1.10", 80, ""))).To(Succeed())
		expectReady(nsA, "invalid", metav1.ConditionFalse, proxyv1alpha1.ReasonDomainInvalid)
		time.Sleep(1100 * time.Millisecond)
		Expect(k8sClient.Create(ctx, newApp(nsB, "valid", proxyv1alpha1.ProxyAppTypePrivate, domain, "192.168.1.20", 80, ""))).To(Succeed())
		expectReady(nsB, "valid", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
	})

	It("blocks routing while a referenced Middleware is missing and recovers automatically", func() {
		ns := newNamespace()
		app := newApp(ns, "app", proxyv1alpha1.ProxyAppTypePrivate, uniq("private.example.com"), "192.168.1.50", 443, "https")
		app.Spec.Middlewares = []proxyv1alpha1.MiddlewareRef{{Name: "auth"}, {Name: "headers"}}
		createMiddleware(ns, "headers")
		Expect(k8sClient.Create(ctx, app)).To(Succeed())

		expectReady(ns, "app", metav1.ConditionFalse, proxyv1alpha1.ReasonMiddlewareNotFound)
		Consistently(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, key(ns, "app"), &traefikv1alpha1.IngressRoute{}))
		}, 2*time.Second, interval).Should(BeTrue())

		By("creating the missing Middleware")
		createMiddleware(ns, "auth")
		expectReady(ns, "app", metav1.ConditionTrue, proxyv1alpha1.ReasonReconciled)
		Eventually(func(g Gomega) {
			ir := getIngressRoute(ns, "app")(g)
			g.Expect(ir.Spec.Routes[0].Middlewares).To(Equal([]traefikv1alpha1.MiddlewareRef{
				{Name: "auth", Namespace: ns},
				{Name: "headers", Namespace: ns},
			}))
		}, timeout, interval).Should(Succeed())

		By("deleting a Middleware in use: the route must be removed")
		Expect(k8sClient.Delete(ctx, &traefikv1alpha1.Middleware{ObjectMeta: metav1.ObjectMeta{Name: "auth", Namespace: ns}})).To(Succeed())
		expectReady(ns, "app", metav1.ConditionFalse, proxyv1alpha1.ReasonMiddlewareNotFound)
		expectGone(&traefikv1alpha1.IngressRoute{}, ns, "app")
	})

	It("does not adopt or delete a pre-existing Service it does not own", func() {
		ns := newNamespace()
		foreign := &corev1.Service{
			ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: ns},
			Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "web", Port: 1234}}},
		}
		Expect(k8sClient.Create(ctx, foreign)).To(Succeed())
		Expect(k8sClient.Create(ctx, newApp(ns, "app", proxyv1alpha1.ProxyAppTypePrivate,
			uniq("private.example.com"), "192.168.1.50", 80, ""))).To(Succeed())
		expectReady(ns, "app", metav1.ConditionFalse, proxyv1alpha1.ReasonReconcileError)

		var svc corev1.Service
		Expect(k8sClient.Get(ctx, key(ns, "app"), &svc)).To(Succeed())
		Expect(svc.Spec.Ports[0].Port).To(Equal(int32(1234)))
		Expect(svc.OwnerReferences).To(BeEmpty())

		Expect(k8sClient.Delete(ctx, &proxyv1alpha1.ProxyApp{ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: ns}})).To(Succeed())
		expectGone(&proxyv1alpha1.ProxyApp{}, ns, "app")
		Expect(k8sClient.Get(ctx, key(ns, "app"), &svc)).To(Succeed())
	})
})

var _ = Describe("ProxyApp CRD validation", func() {
	var ns string
	BeforeEach(func() { ns = newNamespace() })

	valid := func() *proxyv1alpha1.ProxyApp {
		return newApp(ns, "v-"+rand.String(5), proxyv1alpha1.ProxyAppTypePrivate, uniq("private.example.com"), "192.168.1.50", 443, "https")
	}

	It("accepts a valid ProxyApp and defaults scheme to http", func() {
		app := valid()
		app.Spec.Target.Scheme = ""
		Expect(k8sClient.Create(ctx, app)).To(Succeed())
		Expect(app.Spec.Target.Scheme).To(Equal("http"))
	})

	DescribeTable("rejects invalid specs",
		func(mutate func(*proxyv1alpha1.ProxyApp)) {
			app := valid()
			mutate(app)
			err := k8sClient.Create(ctx, app)
			Expect(err).To(HaveOccurred())
			Expect(apierrors.IsInvalid(err)).To(BeTrue(), "got %v", err)
		},
		Entry("missing type", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Type = "" }),
		Entry("unknown type", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Type = "external" }),
		Entry("loopback IP", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.IP = "127.0.0.1" }),
		Entry("link-local IP", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.IP = "169.254.10.1" }),
		Entry("out-of-range octet", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.IP = "192.168.1.256" }),
		Entry("IPv6", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.IP = "fd00::1" }),
		Entry("hostname as target", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.IP = "nas.lan" }),
		Entry("port 0", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.Port = 0 }),
		Entry("port 65536", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.Port = 65536 }),
		Entry("bad scheme", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Target.Scheme = "h2c" }),
		Entry("hostname with underscore", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Domain = "my_app.private.example.com" }),
		Entry("hostname with wildcard", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Domain = "*.private.example.com" }),
		Entry("IP as domain", func(a *proxyv1alpha1.ProxyApp) { a.Spec.Domain = "10.0.0.1" }),
		Entry("empty middleware name", func(a *proxyv1alpha1.ProxyApp) {
			a.Spec.Middlewares = []proxyv1alpha1.MiddlewareRef{{Name: ""}}
		}),
	)
})
