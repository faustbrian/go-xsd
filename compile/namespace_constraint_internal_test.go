package compile

import "testing"

func constraintAny() namespaceConstraint { return namespaceConstraint{any: true} }

func constraintNot(value string) namespaceConstraint {
	return namespaceConstraint{negated: true, negation: value}
}

func constraintSet(members ...string) namespaceConstraint {
	return namespaceConstraint{members: append([]string{}, members...)}
}

// TestNamespaceConstraintIntersect checks XSD 1.0 §3.10.6 cos-aw-intersect in
// both operand orders. "" is absent.
func TestNamespaceConstraintIntersect(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name        string
		left, right namespaceConstraint
		want        namespaceConstraint
		expressible bool
	}{
		{name: "1 same set", left: constraintSet("urn:a", ""), right: constraintSet("", "urn:a"), want: constraintSet("urn:a", ""), expressible: true},
		{name: "1 same negation", left: constraintNot("urn:a"), right: constraintNot("urn:a"), want: constraintNot("urn:a"), expressible: true},
		{name: "2 any with set", left: constraintAny(), right: constraintSet("urn:a"), want: constraintSet("urn:a"), expressible: true},
		{name: "2 any with negation", left: constraintAny(), right: constraintNot(""), want: constraintNot(""), expressible: true},
		{name: "2 any with empty set", left: constraintAny(), right: constraintSet(), want: constraintSet(), expressible: true},
		{name: "3 negation with set", left: constraintNot("urn:a"), right: constraintSet("urn:a", "urn:b", ""), want: constraintSet("urn:b"), expressible: true},
		{name: "3 not absent with set", left: constraintNot(""), right: constraintSet("urn:a", ""), want: constraintSet("urn:a"), expressible: true},
		{name: "3 negation with empty set", left: constraintNot("urn:a"), right: constraintSet(), want: constraintSet(), expressible: true},
		{name: "4 sets", left: constraintSet("urn:a", "urn:b"), right: constraintSet("urn:b", "urn:c"), want: constraintSet("urn:b"), expressible: true},
		{name: "4 disjoint sets", left: constraintSet("urn:a"), right: constraintSet("urn:b"), want: constraintSet(), expressible: true},
		{name: "5 different negations", left: constraintNot("urn:a"), right: constraintNot("urn:b")},
		{name: "6 negation with not absent", left: constraintNot("urn:a"), right: constraintNot(""), want: constraintNot("urn:a"), expressible: true},
	} {
		for _, order := range []struct {
			label       string
			left, right namespaceConstraint
		}{{"forward", test.left, test.right}, {"reversed", test.right, test.left}} {
			got, ok := order.left.intersect(order.right)
			if ok != test.expressible {
				t.Fatalf("%s %s: expressible = %t, want %t", test.name, order.label, ok, test.expressible)
			}
			if ok && !got.sameValue(test.want) {
				t.Fatalf("%s %s: intersect = %+v, want %+v", test.name, order.label, got, test.want)
			}
		}
	}
}

// TestNamespaceConstraintSubset checks XSD 1.0 §3.10.6 cos-ns-subset.
func TestNamespaceConstraintSubset(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name       string
		sub, super namespaceConstraint
		want       bool
	}{
		{name: "1 anything in any", sub: constraintNot("urn:a"), super: constraintAny(), want: true},
		{name: "1 any in any", sub: constraintAny(), super: constraintAny(), want: true},
		{name: "any not in negation", sub: constraintAny(), super: constraintNot("urn:a")},
		{name: "any not in set", sub: constraintAny(), super: constraintSet("urn:a")},
		{name: "2 same negation", sub: constraintNot("urn:a"), super: constraintNot("urn:a"), want: true},
		{name: "2 same not absent", sub: constraintNot(""), super: constraintNot(""), want: true},
		{name: "2 different negations", sub: constraintNot("urn:a"), super: constraintNot("urn:b")},
		{name: "negation not in set", sub: constraintNot("urn:a"), super: constraintSet("urn:b")},
		{name: "3.2.1 subset", sub: constraintSet("urn:a"), super: constraintSet("urn:a", "urn:b"), want: true},
		{name: "3.2.1 empty set", sub: constraintSet(), super: constraintSet("urn:a"), want: true},
		{name: "3.2.1 not a subset", sub: constraintSet("urn:c"), super: constraintSet("urn:a")},
		{name: "3.2.2 outside negation", sub: constraintSet("urn:b"), super: constraintNot("urn:a"), want: true},
		{name: "3.2.2 contains negated", sub: constraintSet("urn:a"), super: constraintNot("urn:a")},
		{name: "3.2.2 contains absent", sub: constraintSet(""), super: constraintNot("urn:a")},
		{name: "3.2.2 empty set in negation", sub: constraintSet(), super: constraintNot(""), want: true},
	} {
		if got := test.sub.subsetOf(test.super); got != test.want {
			t.Fatalf("%s: subsetOf = %t, want %t", test.name, got, test.want)
		}
	}
}
