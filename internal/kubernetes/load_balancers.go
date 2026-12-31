package kubernetes

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// Types of load balancers on AWS, as their price list tells them apart. On
// Scaleway the type is the offer, such as LB-S.
const (
	BalancerNetwork     = "network"
	BalancerApplication = "application"
	BalancerClassic     = "classic"
)

const (
	scalewayBalancerID   = "service.beta.kubernetes.io/scw-loadbalancer-id"
	scalewayBalancerType = "service.beta.kubernetes.io/scw-loadbalancer-type"
	awsScheme            = "service.beta.kubernetes.io/aws-load-balancer-scheme"
	awsInternal          = "service.beta.kubernetes.io/aws-load-balancer-internal"
	awsType              = "service.beta.kubernetes.io/aws-load-balancer-type"
	awsControllerClass   = "service.k8s.aws/nlb"
	internalPrefix       = "internal-" // of the name of an internal ALB or classic one
	scalewaySmallest     = "LB-S"      // when the Service does not ask for a type
)

var (
	// An NLB is name-id.elb.region.amazonaws.com; the others are
	// name-id.region.elb.amazonaws.com.
	networkHost = regexp.MustCompile(`\.elb\.[a-z0-9-]+\.amazonaws\.com(\.cn)?$`)
	otherHost   = regexp.MustCompile(`\.elb\.amazonaws\.com(\.cn)?$`)
)

// LoadBalancer is one that the cluster asked the cloud for, by a Service or
// Ingress. An ALB that several Ingresses share is there once for each.
type LoadBalancer struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`           // of the Service or Ingress
	Type      string `json:"type,omitempty"` // what it is priced as; empty when not known
	SharedBy  int    `json:"sharedBy"`       // how many Ingresses pay for it; 1 when it is not shared
	// Internal is true when the internet cannot reach it.
	Internal bool `json:"internal,omitempty"`
	// Pods is the pods right behind it, for a Service.
	Pods     []string `json:"-"`
	address  string
	selector map[string]string
}

// LoadBalancerList is the load balancers, and what could not be read.
type LoadBalancerList struct {
	Items []LoadBalancer
	// ServicesHidden and IngressesHidden are true when the service account may
	// not list them.
	ServicesHidden  bool
	IngressesHidden bool
}

// ListLoadBalancers lists the Services and Ingresses that have a load balancer
// of the cloud. One that is still waiting for its address is left out.
func (c *Client) ListLoadBalancers(ctx context.Context) (*LoadBalancerList, error) {
	out := &LoadBalancerList{}
	taken := map[string]bool{} // addresses of Services: an ingress controller gives its own to its Ingresses
	err := eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.CoreV1().Services("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			if b, ok := serviceBalancer(&l.Items[i]); ok {
				out.Items = append(out.Items, b)
				taken[b.address] = true
			}
		}
		return l.Continue, nil
	})
	if out.ServicesHidden = IsForbidden(err); err != nil && !out.ServicesHidden {
		return nil, fmt.Errorf("failed to list services: %w", err)
	}
	if out.ServicesHidden { // an Ingress could then be that of a controller
		return out, nil
	}

	shared := map[string][]LoadBalancer{}
	err = eachPage(func(o metav1.ListOptions) (string, error) {
		l, err := c.clientset.NetworkingV1().Ingresses("").List(ctx, o)
		if err != nil {
			return "", err
		}
		for i := range l.Items {
			if b, ok := ingressBalancer(&l.Items[i]); ok && !taken[b.address] {
				shared[b.address] = append(shared[b.address], b)
			}
		}
		return l.Continue, nil
	})
	if out.IngressesHidden = IsForbidden(err); err != nil && !out.IngressesHidden {
		return nil, fmt.Errorf("failed to list ingresses: %w", err)
	}
	for _, list := range shared {
		for _, b := range list {
			b.SharedBy = len(list)
			out.Items = append(out.Items, b)
		}
	}
	for i := range out.Items {
		b := &out.Items[i]
		if len(b.selector) == 0 {
			continue
		}
		pods, err := c.clientset.CoreV1().Pods(b.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(b.selector).String()})
		if err != nil {
			return nil, fmt.Errorf("failed to list the pods behind load balancers: %w", err)
		}
		for _, p := range pods.Items {
			b.Pods = append(b.Pods, p.Name)
		}
	}
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if a.Namespace != b.Namespace {
			return a.Namespace < b.Namespace
		}
		return a.Name < b.Name
	})
	return out, nil
}

func serviceBalancer(s *corev1.Service) (LoadBalancer, bool) {
	if s.Spec.Type != corev1.ServiceTypeLoadBalancer || len(s.Status.LoadBalancer.Ingress) == 0 {
		return LoadBalancer{}, false
	}
	at := s.Status.LoadBalancer.Ingress[0]
	b := LoadBalancer{Namespace: s.Namespace, Name: s.Name, SharedBy: 1, address: at.Hostname + at.IP, selector: s.Spec.Selector, Internal: internalService(s)}
	switch {
	case networkHost.MatchString(at.Hostname):
		b.Type = BalancerNetwork
	case otherHost.MatchString(at.Hostname):
		b.Type = BalancerClassic
	case s.Annotations[scalewayBalancerID] != "":
		b.Type = strings.ToUpper(s.Annotations[scalewayBalancerType])
		if b.Type == "" {
			b.Type = scalewaySmallest
		}
	}
	return b, true
}

// internalService says that the internet cannot reach the load balancer. The AWS
// Load Balancer Controller makes an internal one unless it is told otherwise.
func internalService(s *corev1.Service) bool {
	at := s.Status.LoadBalancer.Ingress[0]
	if ip := net.ParseIP(at.IP); ip != nil {
		return ip.IsPrivate()
	}
	if strings.HasPrefix(at.Hostname, internalPrefix) {
		return true
	}
	if scheme := s.Annotations[awsScheme]; scheme != "" {
		return scheme != "internet-facing"
	}
	if v := s.Annotations[awsInternal]; v != "" {
		return v != "false"
	}
	byController := s.Spec.LoadBalancerClass != nil && *s.Spec.LoadBalancerClass == awsControllerClass
	return byController || s.Annotations[awsType] == "external" || s.Annotations[awsType] == "nlb-ip"
}

func ingressBalancer(i *networkingv1.Ingress) (LoadBalancer, bool) {
	for _, at := range i.Status.LoadBalancer.Ingress {
		if otherHost.MatchString(at.Hostname) {
			return LoadBalancer{Namespace: i.Namespace, Name: i.Name, Type: BalancerApplication, address: at.Hostname, Internal: strings.HasPrefix(at.Hostname, internalPrefix)}, true
		}
	}
	return LoadBalancer{}, false
}
