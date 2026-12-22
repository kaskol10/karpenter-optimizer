package recommender

import (
	"regexp"
	"strconv"
	"strings"
)

// instanceTypeLabel is the requirement that names instance types;
// instanceRulePrefix starts the ones that describe them.
const (
	instanceTypeLabel  = "node.kubernetes.io/instance-type"
	instanceRulePrefix = "karpenter.k8s.aws/instance-"
)

// instanceRule is one NodePool requirement about the instance type.
type instanceRule struct {
	key, operator string
	values        []string
}

// instanceRules are the limits the owner of a NodePool set on its instance
// types: a family, a size, a minimum of memory. A recommendation keeps to
// them, because the reason for them is not visible from the pods running now.
type instanceRules []instanceRule

// instanceRulesOf picks the rules about instance types from a NodePool's
// requirements. unchecked names a rule that cannot be tested against a type
// from its name, vCPUs and memory; the pool must then be left alone.
func instanceRulesOf(requirements []interface{}) (rules instanceRules, unchecked string) {
	for _, req := range requirements {
		m, ok := req.(map[string]interface{})
		if !ok {
			continue
		}
		rule := instanceRule{}
		rule.key, _ = m["key"].(string)
		rule.operator, _ = m["operator"].(string)
		if rule.key != instanceTypeLabel && !strings.HasPrefix(rule.key, instanceRulePrefix) {
			continue
		}
		if values, ok := m["values"].([]interface{}); ok {
			for _, v := range values {
				if s, ok := v.(string); ok {
					rule.values = append(rule.values, s)
				}
			}
		}
		if _, known := instanceLabel(rule.key, "m5.large", 2, 8); !known || !rule.wellFormed() {
			return nil, rule.key
		}
		rules = append(rules, rule)
	}
	return rules, ""
}

func (r instanceRule) wellFormed() bool {
	switch r.operator {
	case "In", "NotIn":
		return true
	case "Gt", "Lt":
		if len(r.values) != 1 {
			return false
		}
		_, err := strconv.ParseFloat(r.values[0], 64)
		return err == nil
	}
	return false
}

// allow is true when a type passes every rule.
func (rules instanceRules) allow(instanceType string, vcpu, memoryGiB float64) bool {
	for _, r := range rules {
		got, _ := instanceLabel(r.key, instanceType, vcpu, memoryGiB)
		if !r.allows(got) {
			return false
		}
	}
	return true
}

func (r instanceRule) allows(got string) bool {
	switch r.operator {
	case "In", "NotIn":
		in := false
		for _, v := range r.values {
			in = in || v == got
		}
		return in == (r.operator == "In")
	}
	limit, _ := strconv.ParseFloat(r.values[0], 64)
	n, err := strconv.ParseFloat(got, 64)
	if err != nil {
		return false
	}
	if r.operator == "Gt" {
		return n > limit
	}
	return n < limit
}

// instanceName splits "c6gn.2xlarge" into category "c", generation "6",
// attributes "gn" and size "2xlarge".
var instanceName = regexp.MustCompile(`^([a-z]+)(\d+)([a-z0-9-]*)\.(.+)$`)

// instanceLabel is the value Karpenter gives a type for a label, or false for
// labels that need more than the type's name, vCPUs and memory.
func instanceLabel(key, instanceType string, vcpu, memoryGiB float64) (string, bool) {
	if key == instanceTypeLabel {
		return instanceType, true
	}
	m := instanceName.FindStringSubmatch(instanceType)
	if m == nil {
		m = []string{"", "", "", "", ""}
	}
	switch strings.TrimPrefix(key, instanceRulePrefix) {
	case "category":
		return m[1], true
	case "generation":
		return m[2], true
	case "family":
		return m[1] + m[2] + m[3], true
	case "size":
		return m[4], true
	case "cpu":
		return strconv.FormatFloat(vcpu, 'f', -1, 64), true
	case "memory": // MiB
		return strconv.FormatFloat(memoryGiB*1024, 'f', -1, 64), true
	case "cpu-manufacturer":
		switch {
		case strings.HasPrefix(m[3], "g"):
			return "aws", true
		case strings.HasPrefix(m[3], "a"):
			return "amd", true
		}
		return "intel", true
	case "hypervisor":
		// The candidates are c, m, r and x types: up to generation 4 they
		// (and x1) run on Xen.
		if gen, _ := strconv.Atoi(m[2]); gen <= 4 && !(m[1] == "x" && gen == 2) {
			return "xen", true
		}
		return "nitro", true
	}
	return "", false
}
