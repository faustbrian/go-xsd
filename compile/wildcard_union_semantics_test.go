package compile_test

import (
	"errors"
	"slices"
	"testing"

	xsd "github.com/faustbrian/go-xsd/v2"
	"github.com/faustbrian/go-xsd/v2/compile"
)

// These tests follow XSD 1.0 Structures, Second Edition, §3.10.6 Attribute
// Wildcard Union (cos-aw-union), which §3.4.2 applies when a complex type
// extends a base that has an attribute wildcard. Each derived type extends
// OtherBase, whose wildcard is not(urn:test), or NotAbsentBase, whose
// wildcard is not(absent).
const wildcardUnionBases = `
 <xs:complexType name="OtherBase">
  <xs:attributeGroup ref="t:OtherTest"/>
 </xs:complexType>
 <xs:complexType name="NotAbsentBase">
  <xs:attributeGroup ref="NotAbsent"/>
 </xs:complexType>`

// extendWildcard declares type name extending base with the derived
// attribute wildcard content, and an element of the same name.
func extendWildcard(name, base, content string) string {
	return `
 <xs:complexType name="` + name + `">
  <xs:complexContent><xs:extension base="t:` + base + `">` + content + `</xs:extension></xs:complexContent>
 </xs:complexType>
 <xs:element name="` + name + `" type="t:` + name + `"/>`
}

func anyAttribute(namespaces string) string {
	return `<xs:anyAttribute namespace="` + namespaces + `" processContents="skip"/>`
}

// assertUnionWildcard checks the compiled wildcard of type name.
func assertUnionWildcard(t *testing.T, set *compile.Set, name string, namespaces []string, targetNamespace string) {
	t.Helper()

	typeDefinition, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: name})
	if !ok || typeDefinition.AttributeWildcard == nil {
		t.Fatalf("complex type %s = %#v, %t; want an attribute wildcard", name, typeDefinition, ok)
	}
	wildcard := typeDefinition.AttributeWildcard
	if !slices.Equal(wildcard.Namespaces, namespaces) ||
		(slices.Contains(namespaces, "##other") && wildcard.TargetNamespace != targetNamespace) {
		t.Fatalf("%s wildcard = %q with target namespace %q, want %q with %q",
			name, wildcard.Namespaces, wildcard.TargetNamespace, namespaces, targetNamespace)
	}
}

func TestOtherUnionedWithSetFollowsCosAwUnionClause5(t *testing.T) {
	t.Parallel()

	set := mustCompileWildcardSchema(t, wildcardUnionBases+
		// Clause 5.4: not(urn:test) ∪ {urn:x} is not(urn:test).
		extendWildcard("Neither", "OtherBase", anyAttribute("urn:x"))+
		// Clause 5.2: not(urn:test) ∪ {urn:test urn:x} is not(absent).
		extendWildcard("Negated", "OtherBase", anyAttribute("##targetNamespace urn:x"))+
		// Clause 5.1: not(urn:test) ∪ {urn:test absent} is any.
		extendWildcard("Both", "OtherBase", anyAttribute("##targetNamespace ##local"))+
		// Clause 4: not(urn:test) ∪ not(urn:imp) is not(absent).
		extendWildcard("TwoOthers", "OtherBase", `<xs:attributeGroup ref="imp:Other"/>`)+
		// Clause 1: the same value unions to itself.
		extendWildcard("SameOther", "OtherBase", anyAttribute("##other")))

	assertUnionWildcard(t, set, "Neither", []string{"##other"}, "urn:test")
	assertAttributeNamespaces(t, set, "Neither", []string{"urn:x", "urn:imp"}, []string{"urn:test"})
	assertUnionWildcard(t, set, "Negated", []string{"##other"}, "")
	assertAttributeNamespaces(t, set, "Negated", []string{"urn:test", "urn:x", "urn:imp"}, nil)
	assertUnionWildcard(t, set, "Both", []string{"##any"}, "")
	assertAttributeNamespaces(t, set, "Both", []string{"urn:test", "urn:x"}, nil)
	assertUnionWildcard(t, set, "TwoOthers", []string{"##other"}, "")
	assertAttributeNamespaces(t, set, "TwoOthers", []string{"urn:test", "urn:imp", "urn:x"}, nil)
	assertUnionWildcard(t, set, "SameOther", []string{"##other"}, "urn:test")
	assertAttributeNamespaces(t, set, "SameOther", []string{"urn:x"}, []string{"urn:test"})
}

func TestOtherUnionedWithSetHoldingAbsentButNotItsNamespaceIsNotExpressible(t *testing.T) {
	t.Parallel()

	// Clause 5.3: not(urn:test) ∪ {absent urn:x} is not expressible.
	_, err := compileWildcardSchema(t, wildcardUnionBases+
		extendWildcard("Inexpressible", "OtherBase", anyAttribute("##local urn:x")))
	if !errors.Is(err, compile.ErrInvalidComponent) ||
		!errorChainContains(err, "complex type {urn:test}Inexpressible: attribute wildcard union is not expressible") {
		t.Fatalf("Compile(##other ∪ {absent urn:x}) error = %v, want a not-expressible wildcard union error", err)
	}
}

func TestNotAbsentUnionedWithSetFollowsCosAwUnionClause6(t *testing.T) {
	t.Parallel()

	set := mustCompileWildcardSchema(t, wildcardUnionBases+
		// Clause 6.2: not(absent) ∪ {urn:x} is not(absent).
		extendWildcard("WithoutAbsent", "NotAbsentBase", anyAttribute("urn:x"))+
		// Clause 6.1: not(absent) ∪ {absent} is any.
		extendWildcard("WithAbsent", "NotAbsentBase", anyAttribute("##local")))

	assertUnionWildcard(t, set, "WithoutAbsent", []string{"##other"}, "")
	assertAttributeNamespaces(t, set, "WithoutAbsent", []string{"urn:test", "urn:x"}, nil)
	assertUnionWildcard(t, set, "WithAbsent", []string{"##any"}, "")
	assertAttributeNamespaces(t, set, "WithAbsent", []string{"urn:test", "urn:x"}, nil)
}

const otherText = `
 <xs:complexType name="OtherText">
  <xs:simpleContent><xs:extension base="xs:string"><xs:attributeGroup ref="t:OtherTest"/></xs:extension></xs:simpleContent>
 </xs:complexType>`

func extendText(name, content string) string {
	return `
 <xs:complexType name="` + name + `">
  <xs:simpleContent><xs:extension base="t:OtherText">` + content + `</xs:extension></xs:simpleContent>
 </xs:complexType>`
}

func TestSimpleContentExtensionUnionsWildcardsByNamespace(t *testing.T) {
	t.Parallel()

	// Simple-content extension takes the same union: clause 5.4, then 5.3.
	set := mustCompileWildcardSchema(t, otherText+extendText("TextNeither", anyAttribute("urn:x")))
	assertUnionWildcard(t, set, "TextNeither", []string{"##other"}, "urn:test")

	_, err := compileWildcardSchema(t, otherText+extendText("TextInexpressible", anyAttribute("##local")))
	if !errors.Is(err, compile.ErrInvalidComponent) ||
		!errorChainContains(err, "complex type {urn:test}TextInexpressible") ||
		!errorChainContains(err, "attribute wildcard union is not expressible") {
		t.Fatalf("Compile(simple content ##other ∪ {absent}) error = %v, want a not-expressible wildcard union error", err)
	}
}

func TestAnonymousExtensionNamesItsElementWhenTheUnionIsNotExpressible(t *testing.T) {
	t.Parallel()

	_, err := compileWildcardSchema(t, wildcardUnionBases+`
 <xs:element name="anonymous">
  <xs:complexType>
   <xs:complexContent><xs:extension base="t:OtherBase">`+anyAttribute("##local")+`</xs:extension></xs:complexContent>
  </xs:complexType>
 </xs:element>`)
	if !errors.Is(err, compile.ErrInvalidComponent) ||
		!errorChainContains(err, "anonymous complex type of element {urn:test}anonymous: attribute wildcard union is not expressible") {
		t.Fatalf("Compile(anonymous ##other ∪ {absent}) error = %v, want a not-expressible wildcard union error", err)
	}
}

func TestRestrictingTheUnionOfTwoOthersWithOtherIsRejected(t *testing.T) {
	t.Parallel()

	// Clause 4 makes TwoOthers not(absent), where earlier releases kept
	// not(urn:test). cos-ns-subset clause 2 then rejects not(urn:test) as a
	// restriction of it.
	_, err := compileWildcardSchema(t, wildcardUnionBases+
		extendWildcard("TwoOthers", "OtherBase", `<xs:attributeGroup ref="imp:Other"/>`)+`
 <xs:complexType name="RestrictsTwoOthers">
  <xs:complexContent>
   <xs:restriction base="t:TwoOthers">
    <xs:anyAttribute namespace="##other" processContents="skip"/>
   </xs:restriction>
  </xs:complexContent>
 </xs:complexType>`)
	if !errorChainContains(err, "attribute wildcard is not a valid restriction of its base") {
		t.Fatalf("Compile(##other restricting not(absent)) error = %v, want an invalid restriction", err)
	}
}
