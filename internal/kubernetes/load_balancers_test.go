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
	cs := fake.NewClientset(s, pod("proxy-1", "proxy"), pod("other-1", "other"))
	l, err := NewClientWithClientset(cs).ListLoadBalancers(context.Background())
	if err != nil || len(l.Items) != 1 || !reflect.DeepEqual(l.Items[0].Pods, []string{"proxy-1"}) {
		t.Errorf("%+v, %v", l, err)
	}
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("down") })
	if _, err := NewClientWithClientset(cs).ListLoadBalancers(context.Background()); err == nil {
		t.Error("pods could not be read and there is no error")
	}
}
