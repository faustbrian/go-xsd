package compile_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	xsd "github.com/faustbrian/go-xsd/v2"
	"github.com/faustbrian/go-xsd/v2/compile"
	"github.com/faustbrian/go-xsd/v2/validate"
)

// Each schema declares three attribute wildcards on one composition path. The
// local wildcard and the first referenced group list no namespace token in
// common, so their intersection is the empty set; XSD 1.0 §3.10.6 clause 4 and XSD 1.1
// §3.10.6.4 clause 3 define that as an expressible wildcard allowing no
// namespace, and the third wildcard then intersects with that empty set.
const disjointAttributeWildcardGroups = `
 <xs:attributeGroup name="B"><xs:anyAttribute namespace="urn:b" processContents="skip"/></xs:attributeGroup>
 <xs:attributeGroup name="C"><xs:anyAttribute namespace="urn:a urn:c" processContents="skip"/></xs:attributeGroup>`

const disjointWildcardsOnNamedType = `
 <xs:complexType name="Named">
  <xs:attributeGroup ref="t:B"/>
  <xs:attributeGroup ref="t:C"/>
  <xs:anyAttribute namespace="urn:a" processContents="skip"/>
 </xs:complexType>
 <xs:element name="named" type="t:Named"/>`

const disjointWildcardsInAttributeGroup = `
 <xs:attributeGroup name="Group">
  <xs:attributeGroup ref="t:B"/>
  <xs:attributeGroup ref="t:C"/>
  <xs:anyAttribute namespace="urn:a" processContents="skip"/>
 </xs:attributeGroup>
 <xs:complexType name="ViaGroup">
  <xs:attributeGroup ref="t:Group"/>
 </xs:complexType>
 <xs:element name="viaGroup" type="t:ViaGroup"/>`

const disjointWildcardsOnAnonymousType = `
 <xs:element name="anonymous">
  <xs:complexType>
   <xs:attributeGroup ref="t:B"/>
   <xs:attributeGroup ref="t:C"/>
   <xs:anyAttribute namespace="urn:a" processContents="skip"/>
  </xs:complexType>
 </xs:element>`

func compileDisjointAttributeWildcards(t *testing.T, components string) *compile.Set {
	t.Helper()

	compiler, err := compile.New(compile.Options{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	set, err := compiler.Compile(context.Background(), compile.Source{
		URI: "https://example.test/wildcards.xsd",
		Content: []byte(`<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema"
 xmlns:t="urn:test"
 targetNamespace="urn:test"
 elementFormDefault="qualified">` + disjointAttributeWildcardGroups + components + `
</xs:schema>`),
	})
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	return set
}

func assertEmptyAttributeWildcard(t *testing.T, label string, wildcard *xsd.Wildcard) {
	t.Helper()

	if wildcard == nil {
		t.Fatalf("%s wildcard = nil, want a wildcard allowing no namespace", label)
	}
	if len(wildcard.Namespaces) != 0 {
		t.Fatalf("%s wildcard namespaces = %q, want none", label, wildcard.Namespaces)
	}
}

func TestCompileNamedComplexTypeIntersectsDisjointAttributeWildcardsToEmpty(t *testing.T) {
	t.Parallel()

	set := compileDisjointAttributeWildcards(t, disjointWildcardsOnNamedType)
	named, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: "Named"})
	if !ok {
		t.Fatal("complex type Named not found")
	}
	assertEmptyAttributeWildcard(t, "Named", named.AttributeWildcard)
}

func TestCompileAttributeGroupIntersectsDisjointAttributeWildcardsToEmpty(t *testing.T) {
	t.Parallel()

	set := compileDisjointAttributeWildcards(t, disjointWildcardsInAttributeGroup)
	group, ok := set.AttributeGroup(xsd.QName{Namespace: "urn:test", Local: "Group"})
	if !ok {
		t.Fatal("attribute group Group not found")
	}
	assertEmptyAttributeWildcard(t, "Group", group.Wildcard)

	viaGroup, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: "ViaGroup"})
	if !ok {
		t.Fatal("complex type ViaGroup not found")
	}
	assertEmptyAttributeWildcard(t, "ViaGroup", viaGroup.AttributeWildcard)
}

func TestCompileAnonymousComplexTypeIntersectsDisjointAttributeWildcardsToEmpty(t *testing.T) {
	t.Parallel()

	set := compileDisjointAttributeWildcards(t, disjointWildcardsOnAnonymousType)
	element, ok := set.Element(xsd.QName{Namespace: "urn:test", Local: "anonymous"})
	if !ok || element.InlineComplexType == nil {
		t.Fatalf("element anonymous = %#v, %t; want an inline complex type", element, ok)
	}
	assertEmptyAttributeWildcard(t, "anonymous", element.InlineComplexType.AttributeWildcard)
}

func TestValidateRejectsAttributesUnderEmptyAttributeWildcardIntersection(t *testing.T) {
	t.Parallel()

	for element, components := range map[string]string{
		"named":     disjointWildcardsOnNamedType,
		"viaGroup":  disjointWildcardsInAttributeGroup,
		"anonymous": disjointWildcardsOnAnonymousType,
	} {
		t.Run(element, func(t *testing.T) {
			t.Parallel()
			assertAttributesRejected(t, element, components)
		})
	}
}

func assertAttributesRejected(t *testing.T, element string, components string) {
	t.Helper()

	{
		validator, err := validate.New(compileDisjointAttributeWildcards(t, components), validate.Options{})
		if err != nil {
			t.Fatalf("validate.New(%s) error = %v", element, err)
		}
		for _, namespace := range []string{"urn:a", "urn:b", "urn:c"} {
			instance := `<t:` + element + ` xmlns:t="urn:test" xmlns:x="` + namespace + `" x:extra="1"/>`
			result, err := validator.Validate(context.Background(), []byte(instance))
			if err != nil {
				t.Fatalf("Validate(%s, %s) error = %v", element, namespace, err)
			}
			assertAttributeNotAllowed(t, element+" "+namespace, result, namespace)
		}
		result, err := validator.Validate(context.Background(), []byte(`<t:`+element+` xmlns:t="urn:test"/>`))
		if err != nil || !result.Valid {
			t.Fatalf("Validate(%s without attributes) = %#v, %v; want valid", element, result, err)
		}
	}
}

func TestCompileRestrictionWithEmptyAttributeWildcardNeedsBaseWildcard(t *testing.T) {
	t.Parallel()

	compiler, err := compile.New(compile.Options{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	restriction := func(base string) compile.Source {
		return compile.Source{
			URI: "https://example.test/restriction.xsd",
			Content: []byte(`<xs:schema
 xmlns:xs="http://www.w3.org/2001/XMLSchema"
 xmlns:t="urn:test"
 targetNamespace="urn:test">` + disjointAttributeWildcardGroups + `
 <xs:complexType name="Base">` + base + `</xs:complexType>
 <xs:complexType name="Derived">
  <xs:complexContent>
   <xs:restriction base="t:Base">
    <xs:attributeGroup ref="t:B"/>
    <xs:anyAttribute namespace="urn:a" processContents="skip"/>
   </xs:restriction>
  </xs:complexContent>
 </xs:complexType>
</xs:schema>`),
		}
	}

	// XSD 1.0 §3.4.6 Derivation Valid (Restriction, Complex) clause 4.1: a
	// present attribute wildcard, even one allowing no namespace, needs a base
	// wildcard.
	_, err = compiler.Compile(context.Background(), restriction(""))
	if !errors.Is(err, compile.ErrInvalidComponent) ||
		!errorChainContains(err, "attribute wildcard is not a valid restriction of its base") {
		t.Fatalf("Compile(restriction adding an empty wildcard to a base without one) error = %v, want the attribute wildcard restriction failure", err)
	}
	set, err := compiler.Compile(
		context.Background(),
		restriction(`<xs:anyAttribute namespace="urn:x" processContents="skip"/>`),
	)
	if err != nil {
		t.Fatalf("Compile(restriction narrowing a base wildcard to the empty set) error = %v", err)
	}
	derived, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: "Derived"})
	if !ok {
		t.Fatal("complex type Derived not found")
	}
	assertEmptyAttributeWildcard(t, "Derived", derived.AttributeWildcard)
}

func TestCompileExtensionUnionsEmptyCompleteWildcardWithBase(t *testing.T) {
	t.Parallel()

	// XSD 1.0 §3.4.2 clause 3.2.2.1.2: when the extension's complete wildcard
	// is present, even with an empty namespace set, the {attribute wildcard} is
	// its union with the base wildcard and takes the complete wildcard's
	// processContents. Here that is skip, so undeclared urn:x attributes are
	// admitted although the base wildcard is strict.
	set := compileDisjointAttributeWildcards(t, `
 <xs:complexType name="Base">
  <xs:anyAttribute namespace="urn:x"/>
 </xs:complexType>
 <xs:complexType name="Extended">
  <xs:complexContent>
   <xs:extension base="t:Base">
    <xs:attributeGroup ref="t:B"/>
    <xs:anyAttribute namespace="urn:a" processContents="skip"/>
   </xs:extension>
  </xs:complexContent>
 </xs:complexType>
 <xs:element name="extended" type="t:Extended"/>
 <xs:element name="anonymousExtended">
  <xs:complexType>
   <xs:complexContent>
    <xs:extension base="t:Base">
     <xs:attributeGroup ref="t:B"/>
     <xs:anyAttribute namespace="urn:a" processContents="skip"/>
    </xs:extension>
   </xs:complexContent>
  </xs:complexType>
 </xs:element>`)

	extended, ok := set.ComplexType(xsd.QName{Namespace: "urn:test", Local: "Extended"})
	if !ok || extended.AttributeWildcard == nil {
		t.Fatalf("complex type Extended = %#v, %t; want an attribute wildcard", extended, ok)
	}
	if got := extended.AttributeWildcard; len(got.Namespaces) != 1 || got.Namespaces[0] != "urn:x" ||
		got.ProcessContents != xsd.ProcessSkip {
		t.Fatalf("Extended wildcard = %#v, want urn:x with skip", got)
	}

	validator, err := validate.New(set, validate.Options{})
	if err != nil {
		t.Fatalf("validate.New() error = %v", err)
	}
	for _, element := range []string{"extended", "anonymousExtended"} {
		result, err := validator.Validate(context.Background(),
			[]byte(`<t:`+element+` xmlns:t="urn:test" xmlns:x="urn:x" x:extra="1"/>`))
		if err != nil || !result.Valid {
			t.Fatalf("Validate(%s, undeclared urn:x) = %#v, %v; want valid under skip", element, result, err)
		}
		for _, namespace := range []string{"urn:a", "urn:b"} {
			result, err := validator.Validate(context.Background(),
				[]byte(`<t:`+element+` xmlns:t="urn:test" xmlns:x="`+namespace+`" x:extra="1"/>`))
			if err != nil {
				t.Fatalf("Validate(%s, %s) error = %v", element, namespace, err)
			}
			assertAttributeNotAllowed(t, element+" "+namespace, result, namespace)
		}
	}
}

func assertAttributeNotAllowed(t *testing.T, label string, result validate.Result, namespace string) {
	t.Helper()

	if result.Valid || len(result.Diagnostics) != 1 {
		t.Fatalf("Validate(%s) = %d diagnostics, valid %t; want one rejection", label, len(result.Diagnostics), result.Valid)
	}
	diagnostic := result.Diagnostics[0]
	if want := "attribute {" + namespace + "}extra is not allowed"; diagnostic.Code != "cvc-complex-type.3.2.2" ||
		diagnostic.Message != want {
		t.Fatalf("Validate(%s) diagnostic = %s: %s; want cvc-complex-type.3.2.2: %s", label, diagnostic.Code, diagnostic.Message, want)
	}
}

func errorChainContains(err error, text string) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if strings.Contains(err.Error(), text) {
			return true
		}
	}
	return false
}
