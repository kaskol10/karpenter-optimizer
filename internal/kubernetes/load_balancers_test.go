package kubernetes

import (
	"context"
	"errors"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func balancerFixtures() []runtime.Object {
	service := func(name, host, ip string, notes map[string]string) *corev1.Service {
		s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: name, Annotations: notes}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer}}
		if host+ip != "" {
			s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: host, IP: ip}}
		}
		return s
	}
	ingress := func(namespace, name, host string) *networkingv1.Ingress {
		i := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		i.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{{Hostname: host}}
		return i
	}
	plain := service("plain", "", "", nil)
	plain.Spec.Type = corev1.ServiceTypeClusterIP
	return []runtime.Object{
		plain,
		service("a-network", "public-0a1b.elb.eu-west-1.amazonaws.com", "", nil),
		service("b-classic", "abc-123.eu-west-1.elb.amazonaws.com", "", nil),
		service("c-offer", "", "192.0.2.1", map[string]string{scalewayBalancerID: "zone/id", scalewayBalancerType: "lb-gp-m"}),
		service("d-default", "", "192.0.2.2", map[string]string{scalewayBalancerID: "zone/id"}),
		service("e-other", "", "192.0.2.3", nil),
		service("f-pending", "", "", nil),
		ingress("shop", "web", "k8s-shared-1.eu-west-1.elb.amazonaws.com"),
		ingress("search", "api", "k8s-shared-1.eu-west-1.elb.amazonaws.com"),
		ingress("shop", "behind-the-controller", "abc-123.eu-west-1.elb.amazonaws.com"),
		ingress("shop", "elsewhere", "web.example.com"),
	}
}

func TestListLoadBalancers(t *testing.T) {
	l, err := NewClientWithClientset(fake.NewClientset(balancerFixtures()...)).ListLoadBalancers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		name, kind string
		shared     int
	}
	var got []row
	for _, b := range l.Items {
		got = append(got, row{b.Namespace + "/" + b.Name, b.Type, b.SharedBy})
	}
	want := []row{
		{"gateway/a-network", BalancerNetwork, 1}, {"gateway/b-classic", BalancerClassic, 1}, {"gateway/c-offer", "LB-GP-M", 1},
		{"gateway/d-default", "LB-S", 1}, {"gateway/e-other", "", 1}, {"search/api", BalancerApplication, 2}, {"shop/web", BalancerApplication, 2},
	}
	if !reflect.DeepEqual(got, want) || l.ServicesHidden || l.IngressesHidden {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestListLoadBalancersWithoutPermission(t *testing.T) {
	for _, c := range []struct {
		resource  string
		err       error
		left      int
		fails     bool
		services  bool
		ingresses bool
	}{
		{"services", apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", nil), 0, false, true, false},
		{"ingresses", apierrors.NewForbidden(schema.GroupResource{Resource: "ingresses"}, "", nil), 5, false, false, true},
		{"services", errors.New("down"), 0, true, false, false},
		{"ingresses", errors.New("down"), 0, true, false, false},
	} {
		cs := fake.NewClientset(balancerFixtures()...)
		cs.PrependReactor("list", c.resource, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, c.err })
		l, err := NewClientWithClientset(cs).ListLoadBalancers(context.Background())
		if c.fails {
			if err == nil {
				t.Errorf("%s: no error", c.resource)
			}
			continue
		}
		if err != nil || len(l.Items) != c.left || l.ServicesHidden != c.services || l.IngressesHidden != c.ingresses {
			t.Errorf("%s: %+v, %v", c.resource, l, err)
		}
	}
}

func TestInternalLoadBalancers(t *testing.T) {
	class := awsControllerClass
	for _, c := range []struct {
		name, host, ip string
		notes          map[string]string
		class          *string
		internal       bool
	}{
		{"a private address", "", "10.0.0.8", nil, nil, true},
		{"a public address", "", "198.51.100.7", nil, nil, false},
		{"internal by name", "internal-a-1.eu-west-1.elb.amazonaws.com", "", nil, nil, true},
		{"in-tree is public", "a-1.eu-west-1.elb.amazonaws.com", "", nil, nil, false},
		{"in-tree internal", "a-1.elb.eu-west-1.amazonaws.com", "", map[string]string{awsInternal: "true"}, nil, true},
		{"the controller is internal", "a-1.elb.eu-west-1.amazonaws.com", "", nil, &class, true},
		{"the controller by type", "a-1.elb.eu-west-1.amazonaws.com", "", map[string]string{awsType: "external"}, nil, true},
		{"the controller, public", "a-1.elb.eu-west-1.amazonaws.com", "", map[string]string{awsScheme: "internet-facing"}, &class, false},
	} {
		s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Annotations: c.notes}, Spec: corev1.ServiceSpec{LoadBalancerClass: c.class}}
		s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: c.host, IP: c.ip}}
		if got := internalService(s); got != c.internal {
			t.Errorf("%s: internal = %v", c.name, got)
		}
	}
}

func TestPodsBehindLoadBalancers(t *testing.T) {
	s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: "public"}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: map[string]string{"app": "proxy"}}}
	s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: "198.51.100.7"}}
	pod := func(name, app string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: name, Labels: map[string]string{"app": app}}}
	}
	inside := func(name, app string) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: name}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": app}}}
	}
	backend := func(name string) networkingv1.IngressBackend {
		return networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: name}}
	}
	alb := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "gateway", Name: "web"}}
	alb.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{{Hostname: "web-1.eu-west-1.elb.amazonaws.com"}}
	first := backend("api")
	alb.Spec.DefaultBackend = &first
	alb.Spec.Rules = []networkingv1.IngressRule{{}, {IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
		Paths: []networkingv1.HTTPIngressPath{{Backend: backend("api")}, {Backend: backend("pages")}, {Backend: backend("missing")}, {}},
	}}}}
	cs := fake.NewClientset(s, alb, inside("api", "api"), inside("pages", "pages"), pod("api-1", "api"), pod("other-1", "other"), pod("pages-1", "pages"), pod("proxy-1", "proxy"))
	l, err := NewClientWithClientset(cs).ListLoadBalancers(context.Background())
	if err != nil || len(l.Items) != 2 || !reflect.DeepEqual(l.Items[0].Pods, []string{"proxy-1"}) || !reflect.DeepEqual(l.Items[1].Pods, []string{"api-1", "pages-1"}) {
		t.Errorf("%+v, %v", l, err)
	}
	lists := 0
	for _, a := range cs.Actions() {
		if a.Matches("list", "pods") {
			lists++
		}
	}
	if lists != 1 {
		t.Errorf("the pods of a namespace were listed %d times", lists)
	}
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("down") })
	if _, err := NewClientWithClientset(cs).ListLoadBalancers(context.Background()); err == nil {
		t.Error("pods could not be read and there is no error")
	}
}

// Only what is known to have no pod behind it is empty.
func TestEmptyLoadBalancers(t *testing.T) {
	service := func(name string, selector map[string]string, ports ...int32) *corev1.Service {
		s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}, Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: selector}}
		s.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{Hostname: name + ".elb.eu-west-1.amazonaws.com"}}
		for _, p := range ports {
			s.Spec.Ports = append(s.Spec.Ports, corev1.ServicePort{Port: p})
		}
		return s
	}
	ingress := func(name string, services ...string) *networkingv1.Ingress {
		i := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name}}
		i.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{{Hostname: name + ".eu-west-1.elb.amazonaws.com"}}
		r := networkingv1.IngressRule{}
		r.HTTP = &networkingv1.HTTPIngressRuleValue{}
		for _, s := range services {
			r.HTTP.Paths = append(r.HTTP.Paths, networkingv1.HTTPIngressPath{Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: s}}})
		}
		i.Spec.Rules = []networkingv1.IngressRule{r}
		return i
	}
	pod := func(app string, phase corev1.PodPhase) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: app + "-1", Labels: map[string]string{"app": app}}, Status: corev1.PodStatus{Phase: phase}}
	}
	app := func(name string) map[string]string { return map[string]string{"app": name} }
	l, err := NewClientWithClientset(fake.NewClientset(
		pod("web", corev1.PodRunning), pod("waits", corev1.PodPending), pod("done", corev1.PodSucceeded),
		service("web", app("web"), 80, 443), service("waits", app("waits"), 443), service("done", app("done"), 443),
		service("gone", app("gone"), 5432), service("elsewhere", nil, 443, 8443),
		ingress("i-gone", "gone"), ingress("i-half", "gone", "web"), ingress("i-action", "gone", "ssl-redirect"), ingress("i-none"),
	)).ListLoadBalancers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	empty, web := map[string]bool{}, map[string]bool{}
	for _, b := range l.Items {
		if b.Empty {
			empty[b.Name] = true
		}
		if b.Web {
			web[b.Name] = true
		}
	}
	if want := map[string]bool{"done": true, "gone": true, "i-gone": true}; !reflect.DeepEqual(empty, want) {
		t.Errorf("empty %v, want %v", empty, want)
	}
	if want := map[string]bool{"web": true, "waits": true, "done": true, "i-gone": true, "i-half": true, "i-action": true, "i-none": true}; !reflect.DeepEqual(web, want) {
		t.Errorf("web %v, want %v", web, want)
	}
}
