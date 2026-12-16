package compile_test

import (
	"context"
	"errors"
	"testing"

	xsd "github.com/faustbrian/go-xsd/v2"
	"github.com/faustbrian/go-xsd/v2/compile"
	"github.com/faustbrian/go-xsd/v2/resolve"
	"github.com/faustbrian/go-xsd/v2/validate"
)

// These tests follow XSD 1.0 Structures, Second Edition. §3.10.2 maps
// ##other to not(the declaring schema's targetNamespace, or absent) and
// ##targetNamespace and ##local to members of a set. §3.10.6 defines
// intersection (cos-aw-intersect), subset (cos-ns-subset), and §3.10.4
// defines which namespaces a constraint allows (cvc-wildcard-namespace).

const importedWildcardSchema = `<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema"
 targetNamespace="urn:imp">
 <xs:attributeGroup name="Other"><xs:anyAttribute namespace="##other" processContents="skip"/></xs:attributeGroup>
 <xs:group name="AnyOther">
  <xs:sequence><xs:any namespace="##other" processContents="skip"/></xs:sequence>
 </xs:group>
 <xs:complexType name="OtherBase">
  <xs:anyAttribute namespace="##other" processContents="skip"/>
 </xs:complexType>
 <xs:complexType name="OpenBase">
  <xs:sequence>
   <xs:any namespace="##other" processContents="lax" minOccurs="0" maxOccurs="unbounded"/>
  </xs:sequence>
 </xs:complexType>
</xs:schema>`

// chameleonWildcardSchema has no target namespace, so including it adopts
// urn:test and its ##targetNamespace resolves to urn:test.
const chameleonWildcardSchema = `<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema">
 <xs:attributeGroup name="ChameleonOwn"><xs:anyAttribute namespace="##targetNamespace" processContents="skip"/></xs:attributeGroup>
</xs:schema>`

const noNamespaceWildcardSchema = `<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema">
 <xs:attributeGroup name="NotAbsent"><xs:anyAttribute namespace="##other" processContents="skip"/></xs:attributeGroup>
</xs:schema>`

// compileWildcardSchema compiles a urn:test schema that may import urn:imp
// and a no-namespace schema, each declaring one ##other attribute group.
func compileWildcardSchema(t *testing.T, components string) (*compile.Set, error) {
	t.Helper()

	resolver, err := resolve.NewMemory(map[string][]byte{
		"https://example.test/imp.xsd":  []byte(importedWildcardSchema),
		"https://example.test/none.xsd": []byte(noNamespaceWildcardSchema),
		"https://example.test/cham.xsd": []byte(chameleonWildcardSchema),
	})
	if err != nil {
		t.Fatalf("NewMemory() error = %v", err)
	}
	compiler, err := compile.New(compile.Options{Resolver: resolver})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return compiler.Compile(context.Background(), compile.Source{
		URI: "https://example.test/test.xsd",
		Content: []byte(`<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema"
 xmlns:t="urn:test"
 xmlns:imp="urn:imp"
 targetNamespace="urn:test"
 elementFormDefault="qualified">
 <xs:import namespace="urn:imp" schemaLocation="imp.xsd"/>
 <xs:import schemaLocation="none.xsd"/>
 <xs:include schemaLocation="cham.xsd"/>
 <xs:attributeGroup name="OtherTest"><xs:anyAttribute namespace="##other" processContents="skip"/></xs:attributeGroup>
 <xs:attributeGroup name="X"><xs:anyAttribute namespace="urn:x" processContents="skip"/></xs:attributeGroup>
 <xs:attributeGroup name="Own"><xs:anyAttribute namespace="##targetNamespace" processContents="skip"/></xs:attributeGroup>` +
			components + `
</xs:schema>`),
	})
}

func mustCompileWildcardSchema(t *testing.T, components string) *compile.Set {
	t.Helper()
	set, err := compileWildcardSchema(t, components)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	return set
}

// assertAttributeNamespaces validates <t:element x:extra="1"/> for each
// attribute namespace and checks that exactly the allowed ones are accepted.
func assertAttributeNamespaces(t *testing.T, set *compile.Set, element string, allowed, rejected []string) {
	t.Helper()

	validator, err := validate.New(set, validate.Options{})
	if err != nil {
		t.Fatalf("validate.New() error = %v", err)
	}
	for _, namespace := range allowed {
		result, err := validator.Validate(context.Background(),
			[]byte(`<t:`+element+` xmlns:t="urn:test" xmlns:x="`+namespace+`" x:extra="1"/>`))
		if err != nil || !result.Valid {
			t.Fatalf("Validate(%s, attribute in %s) = %#v, %v; want valid", element, namespace, result, err)
		}
	}
	for _, namespace := range rejected {
		result, err := validator.Validate(context.Background(),
			[]byte(`<t:`+element+` xmlns:t="urn:test" xmlns:x="`+namespace+`" x:extra="1"/>`))
		if err != nil {
			t.Fatalf("Validate(%s, attribute in %s) error = %v", element, namespace, err)
		}
		assertAttributeNotAllowed(t, element+" "+namespace, result, namespace)
	}
}

func TestOtherIntersectedWithSetKeepsSetMinusTargetNamespace(t *testing.T) {
	t.Parallel()

	// cos-aw-intersect clause 3: {urn:x urn:y} ∩ not(urn:test) ∩ {urn:x}
	// is {urn:x}, so a valid urn:x attribute must be accepted.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="Mixed">
  <xs:attributeGroup ref="t:OtherTest"/>
  <xs:attributeGroup ref="t:X"/>
  <xs:anyAttribute namespace="urn:x urn:y" processContents="skip"/>
 </xs:complexType>
 <xs:element name="mixed" type="t:Mixed"/>`)
	mixed, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: "Mixed"})
	if !ok || mixed.AttributeWildcard == nil {
		t.Fatalf("complex type Mixed = %#v, %t; want an attribute wildcard", mixed, ok)
	}
	if got := mixed.AttributeWildcard.Namespaces; len(got) != 1 || got[0] != "urn:x" {
		t.Fatalf("Mixed wildcard namespaces = %q, want [urn:x]", got)
	}
	assertAttributeNamespaces(t, set, "mixed", []string{"urn:x"}, []string{"urn:y", "urn:test"})
}

func TestTargetNamespaceTokenIntersectsWithItsResolvedNamespace(t *testing.T) {
	t.Parallel()

	// §3.10.2 resolves ##targetNamespace to urn:test; clause 4 then gives
	// {urn:test} ∩ {urn:test} = {urn:test}.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="Self">
  <xs:attributeGroup ref="t:Own"/>
  <xs:anyAttribute namespace="urn:test" processContents="skip"/>
 </xs:complexType>
 <xs:element name="self" type="t:Self"/>`)
	assertAttributeNamespaces(t, set, "self", []string{"urn:test"}, []string{"urn:x"})
}

func TestOtherIntersectedWithOtherOfAnotherTargetNamespaceIsNotExpressible(t *testing.T) {
	t.Parallel()

	// cos-aw-intersect clause 5: not(urn:test) ∩ not(urn:imp) is not
	// expressible, which src-ct.4 (§3.4.3) makes a schema error.
	_, err := compileWildcardSchema(t, `
 <xs:complexType name="TwoOthers">
  <xs:attributeGroup ref="imp:Other"/>
  <xs:anyAttribute namespace="##other" processContents="skip"/>
 </xs:complexType>`)
	if !errors.Is(err, compile.ErrInvalidComponent) ||
		!errorChainContains(err, "complex type {urn:test}TwoOthers: attribute wildcard intersection is not expressible") {
		t.Fatalf("Compile(##other in two target namespaces) error = %v, want a not-expressible wildcard error", err)
	}
}

func TestOtherIntersectedWithOtherOfTheSameTargetNamespaceIsUnchanged(t *testing.T) {
	t.Parallel()

	// cos-aw-intersect clause 1: the same value intersects to itself.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="SameOthers">
  <xs:attributeGroup ref="t:OtherTest"/>
  <xs:anyAttribute namespace="##other" processContents="skip"/>
 </xs:complexType>
 <xs:element name="sameOthers" type="t:SameOthers"/>`)
	assertAttributeNamespaces(t, set, "sameOthers", []string{"urn:x", "urn:imp"}, []string{"urn:test"})
}

func TestOtherIntersectedWithNotAbsentKeepsTheNamespaceNegation(t *testing.T) {
	t.Parallel()

	// cos-aw-intersect clause 6: not(urn:test) ∩ not(absent) is
	// not(urn:test). The no-namespace schema's ##other is not(absent).
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="NotAbsentAndOther">
  <xs:attributeGroup ref="NotAbsent"/>
  <xs:anyAttribute namespace="##other" processContents="skip"/>
 </xs:complexType>
 <xs:element name="notAbsentAndOther" type="t:NotAbsentAndOther"/>`)
	assertAttributeNamespaces(t, set, "notAbsentAndOther", []string{"urn:x"}, []string{"urn:test"})
}

func TestImportedOtherResolvesAgainstItsDeclaringSchema(t *testing.T) {
	t.Parallel()

	// §3.10.2: the imported group's ##other is not(urn:imp), its own
	// schema's target namespace, not the referencing type's urn:test.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="UsesImported">
  <xs:attributeGroup ref="imp:Other"/>
 </xs:complexType>
 <xs:element name="usesImported" type="t:UsesImported"/>`)
	assertAttributeNamespaces(t, set, "usesImported", []string{"urn:test", "urn:x"}, []string{"urn:imp"})
}

func TestRestrictionOfOtherFollowsWildcardSubset(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name      string
		derived   string
		wantValid bool
	}{
		// cos-ns-subset clause 3.2.2: a set without the negated namespace or
		// absent is a subset of not(urn:test).
		{name: "set outside the negation", derived: "urn:a urn:b", wantValid: true},
		// cos-ns-subset clause 2: the same negation is a subset.
		{name: "same negation", derived: "##other", wantValid: true},
		{name: "set with the negated namespace", derived: "##targetNamespace", wantValid: false},
		{name: "set with absent", derived: "##local", wantValid: false},
		{name: "any", derived: "##any", wantValid: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := compileWildcardSchema(t, `
 <xs:complexType name="Base">
  <xs:anyAttribute namespace="##other" processContents="skip"/>
 </xs:complexType>
 <xs:complexType name="Derived">
  <xs:complexContent>
   <xs:restriction base="t:Base">
    <xs:anyAttribute namespace="`+test.derived+`" processContents="skip"/>
   </xs:restriction>
  </xs:complexContent>
 </xs:complexType>`)
			if test.wantValid && err != nil {
				t.Fatalf("Compile(restriction to %s) error = %v, want valid", test.derived, err)
			}
			if !test.wantValid && !errorChainContains(err, "attribute wildcard is not a valid restriction of its base") {
				t.Fatalf("Compile(restriction to %s) error = %v, want an invalid wildcard restriction", test.derived, err)
			}
		})
	}
}

func TestNotAbsentAloneAllowsTheReferencingTypesNamespace(t *testing.T) {
	t.Parallel()

	// §3.10.2: the no-namespace schema's ##other is not(absent), so an
	// attribute in the referencing type's own urn:test is allowed.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="NotAbsentOnly">
  <xs:attributeGroup ref="NotAbsent"/>
 </xs:complexType>
 <xs:element name="notAbsentOnly" type="t:NotAbsentOnly"/>`)
	assertAttributeNamespaces(t, set, "notAbsentOnly", []string{"urn:test", "urn:x"}, nil)
}

func TestNotAbsentFirstIntersectedWithOtherKeepsTheNamespaceNegation(t *testing.T) {
	t.Parallel()

	// cos-aw-intersect clause 6 with not(absent) as the first operand: the
	// group's first reference supplies not(absent), the second not(urn:test).
	set := mustCompileWildcardSchema(t, `
 <xs:attributeGroup name="NotAbsentThenOther">
  <xs:attributeGroup ref="NotAbsent"/>
  <xs:attributeGroup ref="t:OtherTest"/>
 </xs:attributeGroup>
 <xs:complexType name="ReversedNegations">
  <xs:attributeGroup ref="t:NotAbsentThenOther"/>
 </xs:complexType>
 <xs:element name="reversedNegations" type="t:ReversedNegations"/>`)
	assertAttributeNamespaces(t, set, "reversedNegations", []string{"urn:x"}, []string{"urn:test"})
}

func TestImportedModelGroupOtherAllowsTheImportersNamespace(t *testing.T) {
	t.Parallel()

	// §3.10.2 and §3.10.4: the imported group's xs:any ##other is not(urn:imp).
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="UsesImportedGroup">
  <xs:group ref="imp:AnyOther"/>
 </xs:complexType>
 <xs:element name="usesImportedGroup" type="t:UsesImportedGroup"/>`)
	validator, err := validate.New(set, validate.Options{})
	if err != nil {
		t.Fatalf("validate.New() error = %v", err)
	}
	for _, test := range []struct {
		child string
		valid bool
	}{
		{child: `<t:item/>`, valid: true},
		{child: `<x:item xmlns:x="urn:x"/>`, valid: true},
		{child: `<i:item xmlns:i="urn:imp"/>`, valid: false},
	} {
		result, err := validator.Validate(context.Background(),
			[]byte(`<t:usesImportedGroup xmlns:t="urn:test">`+test.child+`</t:usesImportedGroup>`))
		if err != nil || result.Valid != test.valid {
			t.Fatalf("Validate(%s) = %#v, %v; want valid %t", test.child, result, err, test.valid)
		}
	}
}

func TestChameleonTargetNamespaceTokenAdoptsTheIncludingNamespace(t *testing.T) {
	t.Parallel()

	// A chameleon include adopts urn:test, so its ##targetNamespace is
	// urn:test rather than absent.
	set := mustCompileWildcardSchema(t, `
 <xs:complexType name="UsesChameleon">
  <xs:attributeGroup ref="t:ChameleonOwn"/>
 </xs:complexType>
 <xs:element name="usesChameleon" type="t:UsesChameleon"/>`)
	assertAttributeNamespaces(t, set, "usesChameleon", []string{"urn:test"}, []string{"urn:x"})
}

func TestIntersectionKeepsTheLocalWildcardIdentity(t *testing.T) {
	t.Parallel()

	// §3.4.2 clause 2.2.1 gives the complete wildcard the local {annotation};
	// with a local ##any the group wildcard's id and annotation remain, as in
	// earlier releases.
	set := mustCompileWildcardSchema(t, `
 <xs:attributeGroup name="AnyGroup"><xs:anyAttribute processContents="skip"/></xs:attributeGroup>
 <xs:attributeGroup name="AnnotatedGroup">
  <xs:anyAttribute id="group" namespace="urn:x" processContents="skip">
   <xs:annotation><xs:documentation>group wildcard</xs:documentation></xs:annotation>
  </xs:anyAttribute>
 </xs:attributeGroup>
 <xs:complexType name="LocalAnnotated">
  <xs:attributeGroup ref="t:AnyGroup"/>
  <xs:anyAttribute id="local" namespace="urn:x" processContents="skip">
   <xs:annotation><xs:documentation>local wildcard</xs:documentation></xs:annotation>
  </xs:anyAttribute>
 </xs:complexType>
 <xs:complexType name="GroupAnnotated">
  <xs:attributeGroup ref="t:AnnotatedGroup"/>
  <xs:anyAttribute processContents="skip"/>
 </xs:complexType>`)
	for _, test := range []struct{ name, id, documentation string }{
		{name: "LocalAnnotated", id: "local", documentation: "local wildcard"},
		{name: "GroupAnnotated", id: "group", documentation: "group wildcard"},
	} {
		typeDefinition, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: test.name})
		if !ok || typeDefinition.AttributeWildcard == nil {
			t.Fatalf("complex type %s = %#v, %t; want an attribute wildcard", test.name, typeDefinition, ok)
		}
		wildcard := typeDefinition.AttributeWildcard
		if wildcard.ID != test.id || wildcard.Annotation == nil ||
			len(wildcard.Annotation.Documentation) != 1 ||
			wildcard.Annotation.Documentation[0].Content != test.documentation {
			t.Fatalf("%s wildcard = %#v, want id %q and its annotation", test.name, wildcard, test.id)
		}
	}
}

func TestOtherRestrictingAnImportedOtherIsRejected(t *testing.T) {
	t.Parallel()

	// cos-ns-subset clause 2: not(urn:test) is not a subset of not(urn:imp).
	_, err := compileWildcardSchema(t, `
 <xs:complexType name="RestrictsImportedOther">
  <xs:complexContent>
   <xs:restriction base="imp:OtherBase">
    <xs:anyAttribute namespace="##other" processContents="skip"/>
   </xs:restriction>
  </xs:complexContent>
 </xs:complexType>`)
	if !errorChainContains(err, "attribute wildcard is not a valid restriction of its base") {
		t.Fatalf("Compile(##other restricting an imported ##other) error = %v, want an invalid restriction", err)
	}
}

func TestRestrictingAnyToANamespaceSetIsAccepted(t *testing.T) {
	t.Parallel()

	// cos-ns-subset clause 1: any is a superset of every namespace set.
	if _, err := compileWildcardSchema(t, `
 <xs:complexType name="AnyBase"><xs:anyAttribute processContents="skip"/></xs:complexType>
 <xs:complexType name="RestrictsAny">
  <xs:complexContent>
   <xs:restriction base="t:AnyBase">
    <xs:anyAttribute namespace="urn:a ##local" processContents="skip"/>
   </xs:restriction>
  </xs:complexContent>
 </xs:complexType>`); err != nil {
		t.Fatalf("Compile(restricting ##any to a set) error = %v, want valid", err)
	}
}

func TestExtendingAnImportedOpenContentWithAnImporterElementViolatesUPA(t *testing.T) {
	t.Parallel()

	// §3.8.6 Unique Particle Attribution: the imported base ends with
	// xs:any ##other, which is not(urn:imp) and so also matches the appended
	// urn:test element.
	_, err := compileWildcardSchema(t, `
 <xs:complexType name="ExtendsOpenBase">
  <xs:complexContent>
   <xs:extension base="imp:OpenBase">
    <xs:sequence><xs:element name="extra" type="xs:string"/></xs:sequence>
   </xs:extension>
  </xs:complexContent>
 </xs:complexType>`)
	if !errorChainContains(err, "content model violates unique particle attribution") {
		t.Fatalf("Compile(extension after an imported ##other wildcard) error = %v, want a UPA violation", err)
	}
}

func TestNotExpressibleAnonymousTypeErrorNamesItsElement(t *testing.T) {
	t.Parallel()

	// The global element is named with its own target namespace, and a local
	// particle element with the namespace its form gives it.
	for _, test := range []struct {
		name       string
		components string
		want       string
	}{
		{
			name: "global element",
			components: `
 <xs:element name="anonymous">
  <xs:complexType>
   <xs:attributeGroup ref="imp:Other"/>
   <xs:anyAttribute namespace="##other" processContents="skip"/>
  </xs:complexType>
 </xs:element>`,
			want: "anonymous complex type of element {urn:test}anonymous: attribute wildcard intersection is not expressible",
		},
		{
			name: "local element",
			components: `
 <xs:complexType name="Holder">
  <xs:sequence>
   <xs:element name="inner">
    <xs:complexType>
     <xs:attributeGroup ref="imp:Other"/>
     <xs:anyAttribute namespace="##other" processContents="skip"/>
    </xs:complexType>
   </xs:element>
  </xs:sequence>
 </xs:complexType>`,
			want: "anonymous complex type of element {urn:test}inner: attribute wildcard intersection is not expressible",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			_, err := compileWildcardSchema(t, test.components)
			if !errors.Is(err, compile.ErrInvalidComponent) || !errorChainContains(err, test.want) {
				t.Fatalf("Compile() error = %v, want %q", err, test.want)
			}
		})
	}
}
