package xsd

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/faustbrian/go-xsd/v2/datatype"
)

const (
	defaultMaxDocumentBytes int64 = 8 << 20
	defaultMaxParseDepth          = 256
	defaultMaxElements            = 1000000
)

// ParseOptions configures a single document parse. Zero limits select finite
// defaults; negative values are invalid. Owned-work limits are independent of
// serialized source bytes and do not measure exact heap or decoder allocation.
type ParseOptions struct {
	// SystemID is caller-supplied resource identity for trusted location reporting.
	SystemID string
	// MaxDocumentBytes bounds serialized schema bytes; zero selects 8 MiB.
	MaxDocumentBytes int64
	// MaxDepth bounds XML element nesting; zero selects 256.
	MaxDepth int
	// MaxElements bounds XML start elements; zero selects 1,000,000.
	MaxElements int
	// MaxNamespaceEntries bounds cumulative owned namespace copies/declarations,
	// including rebindings. Zero selects 1,000,000 entries.
	MaxNamespaceEntries int
	// MaxModelBytes bounds retained model string occurrences and conservative
	// URI/annotation copy work. Zero selects 64 MiB. Shared backing storage does
	// not merge charges for distinct retained fields or namespace entries.
	MaxModelBytes int64
}

// Parse decodes one XML Schema document without resolving external resources.
// ctx must be non-nil and source must remain unchanged while borrowed. Success
// returns a caller-mutable owned model; failure returns no model. DTD/directive
// processing is forbidden. Finite options admit owned work, not all allocations
// performed inside encoding/xml before it yields a token.
func Parse(ctx context.Context, source []byte, options ParseOptions) (*Document, error) {
	if options.MaxDocumentBytes < 0 || options.MaxDepth < 0 || options.MaxElements < 0 || options.MaxNamespaceEntries < 0 || options.MaxModelBytes < 0 {
		return nil, fmt.Errorf("xsd: parse limits must not be negative")
	}
	limit := options.MaxDocumentBytes
	if limit == 0 {
		limit = defaultMaxDocumentBytes
	}
	if options.MaxDepth == 0 {
		options.MaxDepth = defaultMaxParseDepth
	}
	if options.MaxElements == 0 {
		options.MaxElements = defaultMaxElements
	}
	if int64(len(source)) > limit {
		return nil, fmt.Errorf("%w: document bytes exceed %d", ErrLimitExceeded, limit)
	}
	p := newSchemaParser(ctx, source, options)
	if err := p.prepareAnnotationSpans(options); err != nil {
		return nil, err
	}
	return parseValidated(ctx, source, options, p)
}

func parseValidated(ctx context.Context, source []byte, options ParseOptions, owner ...*schemaParser) (*Document, error) {
	p := newSchemaParser(ctx, source, options)
	if len(owner) > 0 {
		p = owner[0]
	} else if err := p.prepareAnnotationSpans(options); err != nil {
		return nil, err
	}
	decoder := xml.NewDecoder(&contextReader{ctx: ctx, reader: bytes.NewReader(source)})
	decoder.Strict = true
	decoder.Entity = map[string]string{}

	for {
		token, err := decoder.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, located(decoder, options.SystemID, ErrNotSchema)
			}
			return nil, located(decoder, options.SystemID, err)
		}

		switch value := token.(type) {
		case xml.Directive:
			return nil, located(decoder, options.SystemID, ErrDTDForbidden)
		case xml.StartElement:
			if value.Name.Space != Namespace || value.Name.Local != "schema" {
				return nil, located(decoder, options.SystemID, ErrNotSchema)
			}
			document, err := p.parseDocument(decoder, value, options.SystemID)
			if p.err != nil {
				return nil, located(decoder, options.SystemID, p.err)
			}
			return document, err
		}
	}
}

type annotationFrame struct {
	name            xml.Name
	elements        int
	opaqueExtension bool
	notationBase    bool
	captureStart    int64
	capture         bool
}

func validateAnnotationPlacement(
	ctx context.Context,
	source []byte,
	options ParseOptions,
	owner ...*schemaParser,
) error {
	systemID := options.SystemID
	decoder := xml.NewDecoder(&contextReader{ctx: ctx, reader: bytes.NewReader(source)})
	decoder.Strict = true
	decoder.Entity = map[string]string{}
	stack := make([]annotationFrame, 0, 16)
	elements := 0
	notations := make(map[string]struct{})
	notationReferences := make([]string, 0)
	identifiers := make(map[string]struct{})
	for {
		before := decoder.InputOffset()
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			for _, reference := range notationReferences {
				if _, declared := notations[reference]; !declared {
					return located(
						decoder,
						systemID,
						fmt.Errorf("xsd: NOTATION value %q is not declared", reference),
					)
				}
			}
			return nil
		}
		if err != nil {
			return located(decoder, systemID, err)
		}
		switch value := token.(type) {
		case xml.Directive:
			return located(decoder, systemID, ErrDTDForbidden)
		case xml.StartElement:
			elements++
			if elements > options.MaxElements {
				return located(decoder, systemID, fmt.Errorf(
					"%w: element count exceeds %d",
					ErrLimitExceeded,
					options.MaxElements,
				))
			}
			if len(stack)+1 > options.MaxDepth {
				return located(decoder, systemID, fmt.Errorf(
					"%w: element depth exceeds %d",
					ErrLimitExceeded,
					options.MaxDepth,
				))
			}
			opaque := false
			notationBase := false
			if len(stack) > 0 {
				parent := &stack[len(stack)-1]
				opaque = parent.opaqueExtension
				if !opaque {
					switch value.Name {
					case xml.Name{Space: Namespace, Local: "attribute"}:
						switch parent.name {
						case xml.Name{Space: Namespace, Local: "schema"},
							xml.Name{Space: Namespace, Local: "redefine"}:
							for _, attribute := range value.Attr {
								if attribute.Name.Space == "" {
									switch attribute.Name.Local {
									case "use":
										return located(decoder, systemID, fmt.Errorf(
											"xsd: global attribute declaration cannot specify use",
										))
									}
								}
							}
						}
					case xml.Name{Space: Namespace, Local: "annotation"}:
						if parent.name != (xml.Name{Space: Namespace, Local: "schema"}) &&
							parent.elements > 0 {
							return located(
								decoder,
								systemID,
								fmt.Errorf("xsd: annotation must be the first and only annotation child"),
							)
						}
					case xml.Name{Space: Namespace, Local: "enumeration"}:
						if parent.notationBase {
							for _, attribute := range value.Attr {
								if attribute.Name.Space == "" {
									switch attribute.Name.Local {
									case "value":
										if !strings.Contains(attribute.Value, ":") {
											notationReferences = append(notationReferences, attribute.Value)
										}
									}
								}
							}
						}
					}
				}
				parent.elements++
			}
			if !opaque && value.Name.Space == Namespace {
				for _, attribute := range value.Attr {
					if attribute.Name.Space == "" {
						switch attribute.Name.Local {
						case "id":
							if err := datatype.ValidateBuiltInLexical("ID", attribute.Value); err != nil {
								return located(
									decoder,
									systemID,
									fmt.Errorf("xsd: invalid ID %q", attribute.Value),
								)
							}
							if _, duplicate := identifiers[attribute.Value]; duplicate {
								return located(
									decoder,
									systemID,
									fmt.Errorf("xsd: duplicate ID %q", attribute.Value),
								)
							}
							identifiers[attribute.Value] = struct{}{}
						}
					}
				}
			}
			if !opaque {
				switch value.Name {
				case xml.Name{Space: Namespace, Local: "notation"}:
					name := ""
					identifier := false
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "name":
								name = attribute.Value
							case "public", "system":
								identifier = true
							}
						}
					}
					if name == "" || !identifier {
						return located(decoder, systemID, fmt.Errorf(
							"xsd: notation requires a name and public or system identifier",
						))
					}
					notations[name] = struct{}{}
				case xml.Name{Space: Namespace, Local: "restriction"}:
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "base":
								base := strings.TrimSpace(attribute.Value)
								notationBase = base == "NOTATION" || strings.HasSuffix(base, ":NOTATION")
							}
						}
					}
				}
			}
			if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "appinfo", "documentation":
					opaque = true
				}
			}
			stack = append(stack, annotationFrame{
				name: value.Name, opaqueExtension: opaque, notationBase: notationBase,
				capture:      value.Name.Space == Namespace && (value.Name.Local == "documentation" || value.Name.Local == "appinfo"),
				captureStart: decoder.InputOffset(),
			})
		case xml.EndElement:
			frame := stack[len(stack)-1]
			if frame.capture && len(owner) > 0 {
				owner[0].annotationSpans[frame.captureStart] = before - frame.captureStart
			}
			stack = stack[:len(stack)-1]
		}
	}
}

func (p *schemaParser) parseDocument(decoder *xml.Decoder, root xml.StartElement, systemID string) (*Document, error) {
	if err := validateSchemaAttributes(
		root,
		"attributeFormDefault",
		"blockDefault",
		"elementFormDefault",
		"finalDefault",
		"id",
		"targetNamespace",
		"version",
	); err != nil {
		return nil, located(decoder, systemID, err)
	}
	if !p.chargeBytes(len(systemID)) {
		return nil, p.err
	}
	if !p.chargeBytes(len(systemID)) || !p.admitRootNamespaces(root) {
		return nil, p.err
	}
	document := &Document{
		SystemID:             systemID,
		BaseURI:              systemID,
		Namespaces:           make(map[string]string),
		ElementFormDefault:   FormUnqualified,
		AttributeFormDefault: FormUnqualified,
	}

	for _, attribute := range root.Attr {
		switch attribute.Name.Space {
		case "xmlns":
			document.Namespaces[attribute.Name.Local] = attribute.Value
		case "http://www.w3.org/XML/1998/namespace":
			switch attribute.Name.Local {
			case "base":
				baseURI, err := p.resolveURI(systemID, attribute.Value)
				if err != nil {
					return nil, located(decoder, systemID, err)
				}
				document.BaseURI = baseURI
			case "lang":
				document.Language = p.retain(attribute.Value)
			}
		case "":
			switch attribute.Name.Local {
			case "xmlns":
				document.Namespaces[""] = attribute.Value
			case "targetNamespace":
				document.TargetNamespace = p.retain(attribute.Value)
			case "id":
				document.ID = p.retain(attribute.Value)
			case "elementFormDefault":
				form, err := parseForm(p.retain(attribute.Value))
				if err != nil {
					return nil, located(decoder, systemID, err)
				}
				document.ElementFormDefault = form
			case "attributeFormDefault":
				form, err := parseForm(p.retain(attribute.Value))
				if err != nil {
					return nil, located(decoder, systemID, err)
				}
				document.AttributeFormDefault = form
			case "blockDefault":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return nil, located(decoder, systemID, err)
				}
				document.BlockDefault = set
			case "finalDefault":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return nil, located(decoder, systemID, err)
				}
				document.FinalDefault = set
			case "version":
				document.Version = p.retain(attribute.Value)
			}
		}
	}

	componentsStarted := false
	for {
		token, err := p.token(decoder)
		if err != nil {
			return nil, located(decoder, systemID, err)
		}
		switch value := token.(type) {
		case xml.Directive:
			return nil, located(decoder, systemID, ErrDTDForbidden)
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return nil, located(decoder, systemID, parseErr)
				}
				document.Annotations = append(document.Annotations, parsedAnnotation)
			} else if value.Name.Space == Namespace {
				kind, ok := referenceKind(value.Name.Local)
				if ok {
					if componentsStarted {
						return nil, located(
							decoder,
							systemID,
							fmt.Errorf("xsd: %s must precede schema components", kind),
						)
					}
					reference, parseErr := p.parseSchemaReference(kind, document.BaseURI, value)
					if parseErr != nil {
						return nil, located(decoder, systemID, parseErr)
					}
					document.References = append(document.References, reference)
					if kind == ReferenceRedefine {
						redefinition, redefineErr := p.parseRedefinition(
							decoder,
							value,
							reference,
							document.Namespaces,
						)
						if redefineErr != nil {
							return nil, located(decoder, systemID, redefineErr)
						}
						document.Redefinitions = append(document.Redefinitions, redefinition)
						document.References[len(document.References)-1] = redefinition.Reference
					} else {
						annotations, parseErr := p.parseAnnotationChildren(decoder, value)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.References[len(document.References)-1].Annotation = annotations
					}
				} else {
					componentsStarted = true
					switch value.Name.Local {
					case "notation":
						notation, parseErr := p.parseNotation(decoder, value)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.Notations = append(document.Notations, notation)
					case "element":
						element, parseErr := p.parseElement(value, document.Namespaces)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.Elements = append(document.Elements, element)
						if err := p.parseElementBody(
							decoder,
							value,
							&document.Elements[len(document.Elements)-1],
							document.Namespaces,
						); err != nil {
							return nil, located(decoder, systemID, err)
						}
					case "attribute":
						attribute, parseErr := p.parseAttribute(value, document.Namespaces)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.Attributes = append(document.Attributes, attribute)
						inline, annotations, err := p.parseAttributeBody(decoder, value, document.Namespaces)
						if err != nil {
							return nil, located(decoder, systemID, err)
						}
						document.Attributes[len(document.Attributes)-1].InlineSimpleType = inline
						document.Attributes[len(document.Attributes)-1].Annotation = annotations
					case "simpleType":
						simpleType, parseErr := p.parseSimpleType(decoder, value, document.Namespaces)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.SimpleTypes = append(document.SimpleTypes, simpleType)
					case "complexType":
						complexType, parseErr := p.parseComplexType(decoder, value, document.Namespaces)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.ComplexTypes = append(document.ComplexTypes, complexType)
					case "group":
						group, parseErr := p.parseModelGroupDefinition(
							decoder,
							value,
							document.Namespaces,
						)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.ModelGroups = append(document.ModelGroups, group)
					case "attributeGroup":
						group, parseErr := p.parseAttributeGroupDefinition(
							decoder,
							value,
							document.Namespaces,
						)
						if parseErr != nil {
							return nil, located(decoder, systemID, parseErr)
						}
						document.AttributeGroups = append(document.AttributeGroups, group)
					default:
						return nil, located(
							decoder,
							systemID,
							fmt.Errorf("xsd: unknown schema component %q", value.Name.Local),
						)
					}
				}
			} else {
				return nil, located(decoder, systemID, skipUnsupportedElement(decoder, value))
			}
		case xml.EndElement:
			if value.Name == root.Name {
				return document, nil
			}
		}
	}
}

func (p *schemaParser) parseNotation(decoder *xml.Decoder, start xml.StartElement) (Notation, error) {
	if err := validateSchemaAttributes(start, "id", "name", "public", "system"); err != nil {
		return Notation{}, err
	}
	notation := Notation{}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				notation.ID = p.retain(attribute.Value)
			case "name":
				notation.Name = p.retain(attribute.Value)
			case "public":
				notation.Public = p.retain(attribute.Value)
			case "system":
				notation.System = p.retain(attribute.Value)
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return Notation{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return Notation{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return Notation{}, parseErr
				}
				notation.Annotation = &parsedAnnotation
			} else {
				return Notation{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return notation, nil
			}
		}
	}
}

func (p *schemaParser) parseRedefinition(
	decoder *xml.Decoder,
	start xml.StartElement,
	reference SchemaReference,
	namespaces map[string]string,
) (Redefinition, error) {
	if err := validateSchemaAttributes(start, "id", "schemaLocation"); err != nil {
		return Redefinition{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	// This reference is retained both in Document.References and Redefinitions.
	if !p.chargeBytes(len(reference.ID)) || !p.chargeBytes(len(reference.Namespace)) ||
		!p.chargeBytes(len(reference.Location)) || !p.chargeBytes(len(reference.URI)) {
		return Redefinition{}, p.err
	}
	redefinition := Redefinition{Reference: reference}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return Redefinition{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return Redefinition{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space != Namespace {
				return Redefinition{}, skipUnsupportedElement(decoder, value)
			}
			if value.Name.Local == "annotation" {
				annotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return Redefinition{}, parseErr
				}
				redefinition.Reference.Annotation = &annotation
			} else {
				switch value.Name.Local {
				case "simpleType":
					definition, parseErr := p.parseSimpleType(decoder, value, namespaces)
					if parseErr != nil {
						return Redefinition{}, parseErr
					}
					redefinition.SimpleTypes = append(redefinition.SimpleTypes, definition)
				case "complexType":
					definition, parseErr := p.parseComplexType(decoder, value, namespaces)
					if parseErr != nil {
						return Redefinition{}, parseErr
					}
					redefinition.ComplexTypes = append(redefinition.ComplexTypes, definition)
				case "group":
					definition, parseErr := p.parseModelGroupDefinition(decoder, value, namespaces)
					if parseErr != nil {
						return Redefinition{}, parseErr
					}
					redefinition.ModelGroups = append(redefinition.ModelGroups, definition)
				case "attributeGroup":
					definition, parseErr := p.parseAttributeGroupDefinition(decoder, value, namespaces)
					if parseErr != nil {
						return Redefinition{}, parseErr
					}
					redefinition.AttributeGroups = append(redefinition.AttributeGroups, definition)
				default:
					return Redefinition{}, skipUnsupportedElement(decoder, value)
				}
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return redefinition, nil
			}
		}
	}
}

func (p *schemaParser) parseElement(start xml.StartElement, namespaces map[string]string) (Element, error) {
	if err := validateSchemaAttributes(
		start,
		"abstract",
		"block",
		"default",
		"final",
		"fixed",
		"form",
		"id",
		"maxOccurs",
		"minOccurs",
		"name",
		"nillable",
		"ref",
		"substitutionGroup",
		"type",
	); err != nil {
		return Element{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	var element Element
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				element.ID = p.retain(attribute.Value)
			case "name":
				element.Name = p.retain(attribute.Value)
			case "type":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return Element{}, err
				}
				element.Type = name
			case "ref":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return Element{}, err
				}
				element.Ref = name
			case "substitutionGroup":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return Element{}, err
				}
				element.SubstitutionGroup = name
			case "form":
				form, err := parseForm(p.retain(attribute.Value))
				if err != nil {
					return Element{}, err
				}
				element.Form = form
			case "abstract":
				value, err := parseBoolean(attribute.Value)
				if err != nil {
					return Element{}, err
				}
				element.Abstract = value
			case "nillable":
				value, err := parseBoolean(attribute.Value)
				if err != nil {
					return Element{}, err
				}
				element.Nillable = value
			case "default":
				element.Default = p.retain(attribute.Value)
				element.DefaultSet = true
			case "fixed":
				element.Fixed = p.retain(attribute.Value)
				element.FixedSet = true
			case "block":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return Element{}, err
				}
				element.Block = set
			case "final":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return Element{}, err
				}
				element.Final = set
			}
		}
	}
	if element.DefaultSet || element.FixedSet {
		element.ValueNamespaces = p.cloneNamespaces(namespaces)
	}
	return element, nil
}

func (p *schemaParser) parseElementBody(
	decoder *xml.Decoder,
	start xml.StartElement,
	element *Element,
	namespaces map[string]string,
) error {
	namespaces = p.namespaceScope(namespaces, start)
	identityConstraintsStarted := false
	for {
		token, err := p.token(decoder)
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "annotation":
					annotation, parseErr := p.parseAnnotation(decoder, value)
					if parseErr != nil {
						return parseErr
					}
					element.Annotation = &annotation
				case "simpleType":
					if identityConstraintsStarted {
						return fmt.Errorf("xsd: element type must precede identity constraints")
					}
					if element.InlineSimpleType != nil || element.InlineComplexType != nil {
						return fmt.Errorf("xsd: element has multiple inline types")
					}
					typeDefinition, parseErr := p.parseSimpleType(decoder, value, namespaces)
					if parseErr != nil {
						return parseErr
					}
					element.InlineSimpleType = &typeDefinition
				case "complexType":
					if identityConstraintsStarted {
						return fmt.Errorf("xsd: element type must precede identity constraints")
					}
					if element.InlineSimpleType != nil || element.InlineComplexType != nil {
						return fmt.Errorf("xsd: element has multiple inline types")
					}
					typeDefinition, parseErr := p.parseComplexType(decoder, value, namespaces)
					if parseErr != nil {
						return parseErr
					}
					element.InlineComplexType = &typeDefinition
				case string(IdentityUnique), string(IdentityKey), string(IdentityKeyRef):
					kind := IdentityKind(value.Name.Local)
					identityConstraintsStarted = true
					constraint, parseErr := p.parseIdentityConstraint(
						decoder,
						value,
						kind,
						namespaces,
					)
					if parseErr != nil {
						return parseErr
					}
					element.IdentityConstraints = append(
						element.IdentityConstraints,
						constraint,
					)
				default:
					return skipUnsupportedElement(decoder, value)
				}
			} else {
				return skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
		}
	}
}

func (p *schemaParser) parseIdentityConstraint(
	decoder *xml.Decoder,
	start xml.StartElement,
	kind IdentityKind,
	namespaces map[string]string,
) (IdentityConstraint, error) {
	if err := validateSchemaAttributes(start, "id", "name", "refer"); err != nil {
		return IdentityConstraint{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	constraint := IdentityConstraint{
		Kind:       kind,
		Namespaces: p.cloneNamespaces(namespaces),
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				constraint.ID = p.retain(attribute.Value)
			case "name":
				constraint.Name = p.retain(attribute.Value)
			case "refer":
				reference, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return IdentityConstraint{}, err
				}
				constraint.Refer = reference
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return IdentityConstraint{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return IdentityConstraint{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				annotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return IdentityConstraint{}, parseErr
				}
				constraint.Annotation = &annotation
			} else if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "selector", "field":
					if attributeErr := validateSchemaAttributes(value, "id", "xpath"); attributeErr != nil {
						return IdentityConstraint{}, attributeErr
					}
					xpath := ""
					id := ""
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "id":
								id = p.retain(attribute.Value)
							case "xpath":
								xpath = p.retain(attribute.Value)
							}
						}
					}
					switch value.Name.Local {
					case "selector":
						if constraint.Selector != "" {
							return IdentityConstraint{}, fmt.Errorf(
								"xsd: identity constraint has multiple selectors",
							)
						}
						if len(constraint.Fields) > 0 {
							return IdentityConstraint{}, fmt.Errorf(
								"xsd: identity selector must precede fields",
							)
						}
						constraint.Selector = xpath
						constraint.SelectorID = id
					case "field":
						constraint.Fields = append(constraint.Fields, xpath)
						constraint.FieldIDs = append(constraint.FieldIDs, id)
					}
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return IdentityConstraint{}, parseErr
					}
					switch value.Name.Local {
					case "selector":
						constraint.SelectorAnnotation = annotation
					case "field":
						constraint.FieldAnnotations = append(
							constraint.FieldAnnotations,
							annotation,
						)
					}
				default:
					return IdentityConstraint{}, skipUnsupportedElement(decoder, value)
				}
			} else {
				return IdentityConstraint{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return constraint, nil
			}
		}
	}
}

func (p *schemaParser) cloneNamespaces(namespaces map[string]string) map[string]string {
	if !p.admitNamespaceCopy(namespaces) {
		return nil
	}
	clone := make(map[string]string, len(namespaces))
	for prefix, namespace := range namespaces {
		clone[prefix] = namespace
	}
	return clone
}

func skipUnsupportedElement(_ *xml.Decoder, start xml.StartElement) error {
	return fmt.Errorf(
		"xsd: unexpected element {%s}%s in schema grammar",
		start.Name.Space,
		start.Name.Local,
	)
}

func validateSchemaAttributes(start xml.StartElement, allowed ...string) error {
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		allowedSet[name] = struct{}{}
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space != "" || attribute.Name.Local == "xmlns" {
			continue
		}
		if _, ok := allowedSet[attribute.Name.Local]; !ok {
			return fmt.Errorf(
				"xsd: unexpected attribute %q on %s",
				attribute.Name.Local,
				start.Name.Local,
			)
		}
	}
	return nil
}

func attributeValue(start xml.StartElement, name string) string {
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case name:
				return attribute.Value
			}
		}
	}
	return ""
}

func (p *schemaParser) namespaceScope(parent map[string]string, start xml.StartElement) map[string]string {
	declarations := 0
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "xmlns" || attribute.Name.Space == "" && attribute.Name.Local == "xmlns" {
			declarations++
		}
	}
	if declarations == 0 {
		return parent
	}
	if !p.admitNamespaceCopy(parent) {
		return nil
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "xmlns" {
			if !p.admitNamespace(attribute.Name.Local, attribute.Value) {
				return nil
			}
		} else if attribute.Name.Space == "" && attribute.Name.Local == "xmlns" {
			if !p.admitNamespace("", attribute.Value) {
				return nil
			}
		}
	}
	// All copy/declaration charges precede owned map capacity and insertion.
	result := make(map[string]string, len(parent))
	for prefix, uri := range parent {
		result[prefix] = uri
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "xmlns" {
			result[attribute.Name.Local] = attribute.Value
		} else if attribute.Name.Space == "" && attribute.Name.Local == "xmlns" {
			result[""] = attribute.Value
		}
	}
	return result
}

func (p *schemaParser) parseAttribute(start xml.StartElement, namespaces map[string]string) (Attribute, error) {
	if err := validateSchemaAttributes(start, "default", "fixed", "id", "name", "type"); err != nil {
		return Attribute{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	var declaration Attribute
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				declaration.ID = p.retain(attribute.Value)
			case "name":
				declaration.Name = p.retain(attribute.Value)
			case "type":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return Attribute{}, err
				}
				declaration.Type = name
			case "default":
				declaration.Default = p.retain(attribute.Value)
				declaration.DefaultSet = true
			case "fixed":
				declaration.Fixed = p.retain(attribute.Value)
				declaration.FixedSet = true
			}
		}
	}
	if declaration.DefaultSet || declaration.FixedSet {
		declaration.ValueNamespaces = p.cloneNamespaces(namespaces)
	}
	return declaration, nil
}

func (p *schemaParser) parseAttributeBody(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (*SimpleType, *Annotation, error) {
	namespaces = p.namespaceScope(namespaces, start)
	var inline *SimpleType
	var annotation *Annotation
	for {
		token, err := p.token(decoder)
		if err != nil {
			return nil, nil, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return nil, nil, ErrDTDForbidden
		case xml.StartElement:
			switch value.Name {
			case xml.Name{Space: Namespace, Local: "annotation"}:
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return nil, nil, parseErr
				}
				annotation = &parsedAnnotation
			case xml.Name{Space: Namespace, Local: "simpleType"}:
				if inline != nil {
					return nil, nil, fmt.Errorf("xsd: attribute has multiple inline types")
				}
				typeDefinition, parseErr := p.parseSimpleType(decoder, value, namespaces)
				if parseErr != nil {
					return nil, nil, parseErr
				}
				inline = &typeDefinition
			default:
				return nil, nil, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return inline, annotation, nil
			}
		}
	}
}

func (p *schemaParser) parseSimpleType(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (SimpleType, error) {
	if err := validateSchemaAttributes(start, "final", "id", "name"); err != nil {
		return SimpleType{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	var simpleType SimpleType
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				simpleType.ID = p.retain(attribute.Value)
			case "name":
				simpleType.Name = p.retain(attribute.Value)
			case "final":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return SimpleType{}, err
				}
				simpleType.Final = set
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return SimpleType{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return SimpleType{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				childNamespaces := p.namespaceScope(namespaces, value)
				switch value.Name.Local {
				case "annotation":
					annotation, parseErr := p.parseAnnotation(decoder, value)
					if parseErr != nil {
						return SimpleType{}, parseErr
					}
					simpleType.Annotation = &annotation
				case "restriction":
					if simpleType.Variety != "" {
						return SimpleType{}, fmt.Errorf("xsd: simple type has multiple varieties")
					}
					if attributeErr := validateSchemaAttributes(value, "base", "id"); attributeErr != nil {
						return SimpleType{}, attributeErr
					}
					simpleType.Variety = SimpleRestriction
					simpleType.VarietyID = p.retain(attributeValue(value, "id"))
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "base":
								base, parseErr := p.parseQName(attribute.Value, childNamespaces)
								if parseErr != nil {
									return SimpleType{}, parseErr
								}
								simpleType.Base = base
							}
						}
					}
					if parseErr := p.parseRestrictionFacets(
						decoder,
						value,
						&simpleType,
						childNamespaces,
					); parseErr != nil {
						return SimpleType{}, parseErr
					}
				case "list":
					if simpleType.Variety != "" {
						return SimpleType{}, fmt.Errorf("xsd: simple type has multiple varieties")
					}
					if attributeErr := validateSchemaAttributes(value, "id", "itemType"); attributeErr != nil {
						return SimpleType{}, attributeErr
					}
					simpleType.Variety = SimpleList
					simpleType.VarietyID = p.retain(attributeValue(value, "id"))
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "itemType":
								itemType, parseErr := p.parseQName(attribute.Value, childNamespaces)
								if parseErr != nil {
									return SimpleType{}, parseErr
								}
								simpleType.ItemType = itemType
							}
						}
					}
					children, annotation, parseErr := p.parseInlineSimpleTypes(decoder, value, childNamespaces)
					if parseErr != nil {
						return SimpleType{}, parseErr
					}
					if len(children) > 0 {
						simpleType.InlineItem = &children[0]
						if len(children) > 1 {
							return SimpleType{}, fmt.Errorf("xsd: list has multiple inline item types")
						}
					}
					simpleType.VarietyAnnotation = annotation
				case "union":
					if simpleType.Variety != "" {
						return SimpleType{}, fmt.Errorf("xsd: simple type has multiple varieties")
					}
					if attributeErr := validateSchemaAttributes(value, "id", "memberTypes"); attributeErr != nil {
						return SimpleType{}, attributeErr
					}
					simpleType.Variety = SimpleUnion
					simpleType.VarietyID = p.retain(attributeValue(value, "id"))
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "memberTypes":
								if !p.chargeBytes(len(attribute.Value)) {
									return SimpleType{}, p.err
								}
								for _, member := range strings.Fields(attribute.Value) {
									memberType, parseErr := p.parseQName(member, childNamespaces)
									if parseErr != nil {
										return SimpleType{}, parseErr
									}
									simpleType.MemberTypes = append(simpleType.MemberTypes, memberType)
								}
							}
						}
					}
					children, annotation, parseErr := p.parseInlineSimpleTypes(decoder, value, childNamespaces)
					if parseErr != nil {
						return SimpleType{}, parseErr
					}
					simpleType.InlineMembers = append(simpleType.InlineMembers, children...)
					simpleType.VarietyAnnotation = annotation
				default:
					return SimpleType{}, skipUnsupportedElement(decoder, value)
				}
			} else {
				return SimpleType{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				if simpleType.Variety == "" {
					return SimpleType{}, fmt.Errorf(
						"xsd: simple type must contain a restriction, list, or union",
					)
				}
				return simpleType, nil
			}
		}
	}
}

func (p *schemaParser) parseInlineSimpleTypes(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) ([]SimpleType, *Annotation, error) {
	namespaces = p.namespaceScope(namespaces, start)
	var result []SimpleType
	var annotation *Annotation
	for {
		token, err := p.token(decoder)
		if err != nil {
			return nil, nil, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return nil, nil, ErrDTDForbidden
		case xml.StartElement:
			switch value.Name {
			case xml.Name{Space: Namespace, Local: "annotation"}:
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return nil, nil, parseErr
				}
				annotation = &parsedAnnotation
			case xml.Name{Space: Namespace, Local: "simpleType"}:
				typeDefinition, parseErr := p.parseSimpleType(decoder, value, namespaces)
				if parseErr != nil {
					return nil, nil, parseErr
				}
				result = append(result, typeDefinition)
			default:
				return nil, nil, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return result, annotation, nil
			}
		}
	}
}

func (p *schemaParser) parseRestrictionFacets(
	decoder *xml.Decoder,
	start xml.StartElement,
	simpleType *SimpleType,
	namespaces map[string]string,
) error {
	namespaces = p.namespaceScope(namespaces, start)
	facetsStarted := false
	for {
		token, err := p.token(decoder)
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "annotation":
					annotation, parseErr := p.parseAnnotation(decoder, value)
					if parseErr != nil {
						return parseErr
					}
					simpleType.VarietyAnnotation = &annotation
				case "simpleType":
					if simpleType.InlineBase != nil {
						return fmt.Errorf("xsd: restriction has multiple inline base types")
					}
					if facetsStarted {
						return fmt.Errorf("xsd: restriction base type must precede facets")
					}
					base, parseErr := p.parseSimpleType(decoder, value, namespaces)
					if parseErr != nil {
						return parseErr
					}
					simpleType.InlineBase = &base
				default:
					if _, ok := parseFacetKind(value.Name.Local); ok {
						facetsStarted = true
						facet, parseErr := p.parseFacet(decoder, value, namespaces)
						if parseErr != nil {
							return parseErr
						}
						simpleType.Facets = append(simpleType.Facets, facet)
					} else {
						return skipUnsupportedElement(decoder, value)
					}
				}
			} else {
				return skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
		}
	}
}

func (p *schemaParser) parseFacet(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (Facet, error) {
	if err := validateSchemaAttributes(start, "fixed", "id", "value"); err != nil {
		return Facet{}, err
	}
	kind, ok := parseFacetKind(start.Name.Local)
	if !ok {
		return Facet{}, fmt.Errorf("xsd: unknown facet %q", start.Name.Local)
	}
	facet := Facet{
		Kind:       kind,
		Namespaces: p.cloneNamespaces(p.namespaceScope(namespaces, start)),
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				facet.ID = p.retain(attribute.Value)
			case "value":
				facet.Value = p.retain(attribute.Value)
			case "fixed":
				fixed, err := parseBoolean(attribute.Value)
				if err != nil {
					return Facet{}, err
				}
				facet.Fixed = fixed
			}
		}
	}
	annotation, err := p.parseAnnotationChildren(decoder, start)
	if err != nil {
		return Facet{}, err
	}
	facet.Annotation = annotation
	return facet, nil
}

func parseFacetKind(local string) (FacetKind, bool) {
	switch FacetKind(local) {
	case FacetLength, FacetMinLength, FacetMaxLength, FacetPattern,
		FacetEnumeration, FacetWhiteSpace, FacetMaxInclusive,
		FacetMaxExclusive, FacetMinInclusive, FacetMinExclusive,
		FacetTotalDigits, FacetFractionDigits:
		return FacetKind(local), true
	default:
		return "", false
	}
}

func (p *schemaParser) parseComplexType(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (ComplexType, error) {
	if err := validateSchemaAttributes(
		start,
		"abstract",
		"block",
		"final",
		"id",
		"mixed",
		"name",
	); err != nil {
		return ComplexType{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	var complexType ComplexType
	attributesStarted := false
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				complexType.ID = p.retain(attribute.Value)
			case "name":
				complexType.Name = p.retain(attribute.Value)
			case "abstract":
				value, err := parseBoolean(attribute.Value)
				if err != nil {
					return ComplexType{}, err
				}
				complexType.Abstract = value
			case "mixed":
				value, err := parseBoolean(attribute.Value)
				if err != nil {
					return ComplexType{}, err
				}
				complexType.Mixed = value
				complexType.MixedSet = true
			case "block":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return ComplexType{}, err
				}
				complexType.Block = set
			case "final":
				set, err := parseDerivationSet(p.retain(attribute.Value))
				if err != nil {
					return ComplexType{}, err
				}
				complexType.Final = set
			}
		}
	}

	for {
		token, err := p.token(decoder)
		if err != nil {
			return ComplexType{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ComplexType{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "annotation":
					annotation, parseErr := p.parseAnnotation(decoder, value)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					complexType.Annotation = &annotation
				case "group":
					if attributesStarted || complexType.AttributeWildcard != nil {
						return ComplexType{}, fmt.Errorf("xsd: complex type content must precede attributes")
					}
					if complexType.Derivation != "" || complexType.Content != nil {
						return ComplexType{}, fmt.Errorf("xsd: complex type has multiple content models")
					}
					particle, parseErr := p.parseGroupReferenceParticle(value, namespaces)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					particle.Annotation = annotation
					complexType.Content = &ModelGroup{
						Compositor: Sequence,
						Particles:  []Particle{particle},
					}
				case "anyAttribute":
					if complexType.AttributeWildcard != nil {
						return ComplexType{}, fmt.Errorf("xsd: complex type has multiple attribute wildcards")
					}
					wildcard, parseErr := p.parseWildcard(value)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					wildcard.Annotation = annotation
					complexType.AttributeWildcard = &wildcard
				case "complexContent", "simpleContent":
					if attributesStarted || complexType.AttributeWildcard != nil {
						return ComplexType{}, fmt.Errorf("xsd: complex type content must precede attributes")
					}
					if complexType.Derivation != "" || complexType.Content != nil {
						return ComplexType{}, fmt.Errorf("xsd: complex type has multiple content models")
					}
					complexType.SimpleContent = value.Name.Local == "simpleContent"
					if parseErr := p.parseContentDerivation(
						decoder,
						value,
						&complexType,
						namespaces,
					); parseErr != nil {
						return ComplexType{}, parseErr
					}
				case "attribute":
					if complexType.AttributeWildcard != nil {
						return ComplexType{}, fmt.Errorf("xsd: attribute must precede anyAttribute")
					}
					attributesStarted = true
					attribute, parseErr := p.parseAttributeUse(value, namespaces)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					complexType.Attributes = append(complexType.Attributes, attribute)
					inline, annotations, err := p.parseAttributeBody(decoder, value, namespaces)
					if err != nil {
						return ComplexType{}, err
					}
					complexType.Attributes[len(complexType.Attributes)-1].InlineSimpleType = inline
					complexType.Attributes[len(complexType.Attributes)-1].Annotation = annotations
				case "attributeGroup":
					if complexType.AttributeWildcard != nil {
						return ComplexType{}, fmt.Errorf("xsd: attributeGroup must precede anyAttribute")
					}
					attributesStarted = true
					reference, parseErr := p.parseAttributeGroupReference(value, namespaces)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					complexType.AttributeGroupRefs = append(
						complexType.AttributeGroupRefs,
						reference,
					)
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return ComplexType{}, parseErr
					}
					// The structured reference retains a second QName occurrence even
					// though its strings share backing storage with the legacy slice.
					if !p.chargeBytes(len(reference.Namespace)) || !p.chargeBytes(len(reference.Local)) {
						return ComplexType{}, p.err
					}
					complexType.AttributeGroupReferences = append(
						complexType.AttributeGroupReferences,
						AttributeGroupReference{
							ID: p.retain(attributeValue(value, "id")), Ref: reference, Annotation: annotation,
						},
					)
				default:
					if compositor, ok := parseCompositor(value.Name.Local); ok {
						if attributesStarted || complexType.AttributeWildcard != nil {
							return ComplexType{}, fmt.Errorf("xsd: complex type content must precede attributes")
						}
						if complexType.Derivation != "" || complexType.Content != nil {
							return ComplexType{}, fmt.Errorf("xsd: complex type has multiple content models")
						}
						group, parseErr := p.parseModelGroup(decoder, value, compositor, namespaces)
						if parseErr != nil {
							return ComplexType{}, parseErr
						}
						if parseErr := setModelGroupOccurrence(&group, value); parseErr != nil {
							return ComplexType{}, parseErr
						}
						complexType.Content = &group
					} else {
						return ComplexType{}, skipUnsupportedElement(decoder, value)
					}
				}
			} else {
				return ComplexType{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return complexType, nil
			}
		}
	}
}

func (p *schemaParser) parseContentDerivation(
	decoder *xml.Decoder,
	start xml.StartElement,
	complexType *ComplexType,
	namespaces map[string]string,
) error {
	allowed := []string{"id"}
	if start.Name.Local == "complexContent" {
		allowed = append(allowed, "mixed")
	}
	if err := validateSchemaAttributes(start, allowed...); err != nil {
		return err
	}
	complexType.ContentID = p.retain(attributeValue(start, "id"))
	namespaces = p.namespaceScope(namespaces, start)
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "mixed":
				mixed, err := parseBoolean(attribute.Value)
				if err != nil {
					return err
				}
				complexType.Mixed = mixed
				complexType.MixedSet = true
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ErrDTDForbidden
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				annotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return parseErr
				}
				complexType.ContentAnnotation = &annotation
			} else if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "extension", "restriction":
					if complexType.Derivation != "" {
						return fmt.Errorf("xsd: content has multiple derivations")
					}
					childNamespaces := p.namespaceScope(namespaces, value)
					complexType.Derivation = Derivation(value.Name.Local)
					for _, attribute := range value.Attr {
						if attribute.Name.Space == "" {
							switch attribute.Name.Local {
							case "base":
								base, parseErr := p.parseQName(attribute.Value, childNamespaces)
								if parseErr != nil {
									return parseErr
								}
								complexType.Base = base
							}
						}
					}
					if err := p.parseDerivationBody(decoder, value, complexType, childNamespaces); err != nil {
						return err
					}
				default:
					return skipUnsupportedElement(decoder, value)
				}
			} else {
				return skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
		}
	}
}

func (p *schemaParser) parseDerivationBody(
	decoder *xml.Decoder,
	start xml.StartElement,
	complexType *ComplexType,
	namespaces map[string]string,
) error {
	if err := validateSchemaAttributes(start, "base", "id"); err != nil {
		return err
	}
	complexType.DerivationID = p.retain(attributeValue(start, "id"))
	namespaces = p.namespaceScope(namespaces, start)
	attributesStarted := false
	facetsStarted := false
	for {
		token, err := p.token(decoder)
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				simpleRestriction := complexType.SimpleContent &&
					complexType.Derivation == DerivationRestriction
				if simpleRestriction && value.Name.Local == "simpleType" {
					if complexType.InlineSimpleType != nil {
						return fmt.Errorf("xsd: restriction has multiple inline simple types")
					}
					if facetsStarted || attributesStarted || complexType.AttributeWildcard != nil {
						return fmt.Errorf("xsd: restriction type must precede facets and attributes")
					}
					typeDefinition, parseErr := p.parseSimpleType(
						decoder,
						value,
						namespaces,
					)
					if parseErr != nil {
						return parseErr
					}
					complexType.InlineSimpleType = &typeDefinition
				} else if _, facet := parseFacetKind(value.Name.Local); simpleRestriction && facet {
					if attributesStarted || complexType.AttributeWildcard != nil {
						return fmt.Errorf("xsd: restriction facets must precede attributes")
					}
					facetsStarted = true
					facet, parseErr := p.parseFacet(decoder, value, namespaces)
					if parseErr != nil {
						return parseErr
					}
					complexType.SimpleFacets = append(complexType.SimpleFacets, facet)
				} else {
					switch value.Name.Local {
					case "annotation":
						annotation, parseErr := p.parseAnnotation(decoder, value)
						if parseErr != nil {
							return parseErr
						}
						complexType.DerivationAnnotation = &annotation
					case "group":
						if attributesStarted || complexType.AttributeWildcard != nil {
							return fmt.Errorf("xsd: derivation content must precede attributes")
						}
						if complexType.Content != nil {
							return fmt.Errorf("xsd: derivation has multiple content models")
						}
						particle, parseErr := p.parseGroupReferenceParticle(value, namespaces)
						if parseErr != nil {
							return parseErr
						}
						annotation, parseErr := p.parseAnnotationChildren(decoder, value)
						if parseErr != nil {
							return parseErr
						}
						particle.Annotation = annotation
						complexType.Content = &ModelGroup{
							Compositor: Sequence,
							Particles:  []Particle{particle},
						}
					case "anyAttribute":
						if complexType.AttributeWildcard != nil {
							return fmt.Errorf("xsd: derivation has multiple attribute wildcards")
						}
						wildcard, parseErr := p.parseWildcard(value)
						if parseErr != nil {
							return parseErr
						}
						annotation, parseErr := p.parseAnnotationChildren(decoder, value)
						if parseErr != nil {
							return parseErr
						}
						wildcard.Annotation = annotation
						complexType.AttributeWildcard = &wildcard
					case "attribute":
						if complexType.AttributeWildcard != nil {
							return fmt.Errorf("xsd: attribute must precede anyAttribute")
						}
						attributesStarted = true
						attribute, parseErr := p.parseAttributeUse(value, namespaces)
						if parseErr != nil {
							return parseErr
						}
						complexType.Attributes = append(complexType.Attributes, attribute)
						inline, annotations, err := p.parseAttributeBody(decoder, value, namespaces)
						if err != nil {
							return err
						}
						complexType.Attributes[len(complexType.Attributes)-1].InlineSimpleType = inline
						complexType.Attributes[len(complexType.Attributes)-1].Annotation = annotations
					case "attributeGroup":
						if complexType.AttributeWildcard != nil {
							return fmt.Errorf("xsd: attributeGroup must precede anyAttribute")
						}
						attributesStarted = true
						reference, parseErr := p.parseAttributeGroupReference(value, namespaces)
						if parseErr != nil {
							return parseErr
						}
						complexType.AttributeGroupRefs = append(
							complexType.AttributeGroupRefs,
							reference,
						)
						annotation, parseErr := p.parseAnnotationChildren(decoder, value)
						if parseErr != nil {
							return parseErr
						}
						if !p.chargeBytes(len(reference.Namespace)) || !p.chargeBytes(len(reference.Local)) {
							return p.err
						}
						complexType.AttributeGroupReferences = append(
							complexType.AttributeGroupReferences,
							AttributeGroupReference{
								ID: p.retain(attributeValue(value, "id")), Ref: reference, Annotation: annotation,
							},
						)
					default:
						if compositor, ok := parseCompositor(value.Name.Local); ok {
							if attributesStarted || complexType.AttributeWildcard != nil {
								return fmt.Errorf("xsd: derivation content must precede attributes")
							}
							if complexType.Content != nil {
								return fmt.Errorf("xsd: derivation has multiple content models")
							}
							group, parseErr := p.parseModelGroup(decoder, value, compositor, namespaces)
							if parseErr != nil {
								return parseErr
							}
							if parseErr := setModelGroupOccurrence(&group, value); parseErr != nil {
								return parseErr
							}
							complexType.Content = &group
						} else {
							return skipUnsupportedElement(decoder, value)
						}
					}
				}
			} else {
				return skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return nil
			}
		}
	}
}

func parseCompositor(local string) (Compositor, bool) {
	switch local {
	case "sequence":
		return Sequence, true
	case "choice":
		return Choice, true
	case "all":
		return All, true
	default:
		return "", false
	}
}

func (p *schemaParser) parseModelGroup(
	decoder *xml.Decoder,
	start xml.StartElement,
	compositor Compositor,
	namespaces map[string]string,
) (ModelGroup, error) {
	if err := validateSchemaAttributes(start, "id", "maxOccurs", "minOccurs"); err != nil {
		return ModelGroup{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	group := ModelGroup{ID: p.retain(attributeValue(start, "id")), Compositor: compositor}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return ModelGroup{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ModelGroup{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return ModelGroup{}, parseErr
				}
				group.Annotation = &parsedAnnotation
			} else if value.Name == (xml.Name{Space: Namespace, Local: "element"}) {
				element, parseErr := p.parseElement(value, namespaces)
				if parseErr != nil {
					return ModelGroup{}, parseErr
				}
				particle, parseErr := parseOccurrence(value)
				if parseErr != nil {
					return ModelGroup{}, parseErr
				}
				particle.Element = &element
				group.Particles = append(group.Particles, particle)
				if err := p.parseElementBody(
					decoder,
					value,
					group.Particles[len(group.Particles)-1].Element,
					namespaces,
				); err != nil {
					return ModelGroup{}, err
				}
			} else if value.Name.Space == Namespace {
				switch value.Name.Local {
				case "any":
					particle, parseErr := parseOccurrence(value)
					if parseErr != nil {
						return ModelGroup{}, parseErr
					}
					wildcard, parseErr := p.parseWildcard(value)
					if parseErr != nil {
						return ModelGroup{}, parseErr
					}
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return ModelGroup{}, parseErr
					}
					wildcard.Annotation = annotation
					particle.Wildcard = &wildcard
					group.Particles = append(group.Particles, particle)
				case "group":
					particle, parseErr := p.parseGroupReferenceParticle(value, namespaces)
					if parseErr != nil {
						return ModelGroup{}, parseErr
					}
					annotation, parseErr := p.parseAnnotationChildren(decoder, value)
					if parseErr != nil {
						return ModelGroup{}, parseErr
					}
					particle.Annotation = annotation
					group.Particles = append(group.Particles, particle)
				default:
					if childCompositor, ok := parseCompositor(value.Name.Local); ok {
						particle, parseErr := parseOccurrence(value)
						if parseErr != nil {
							return ModelGroup{}, parseErr
						}
						child, parseErr := p.parseModelGroup(decoder, value, childCompositor, namespaces)
						if parseErr != nil {
							return ModelGroup{}, parseErr
						}
						particle.Group = &child
						group.Particles = append(group.Particles, particle)
					} else {
						return ModelGroup{}, skipUnsupportedElement(decoder, value)
					}
				}
			} else {
				return ModelGroup{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return group, nil
			}
		}
	}
}

func setModelGroupOccurrence(group *ModelGroup, start xml.StartElement) error {
	occurrence, err := parseOccurrence(start)
	if err != nil {
		return err
	}
	group.MinOccurs = occurrence.MinOccurs
	group.MaxOccurs = occurrence.MaxOccurs
	group.Unbounded = occurrence.Unbounded
	group.OccursSet = true
	return nil
}

func (p *schemaParser) parseGroupReferenceParticle(
	start xml.StartElement,
	namespaces map[string]string,
) (Particle, error) {
	if err := validateSchemaAttributes(start, "id", "maxOccurs", "minOccurs", "ref"); err != nil {
		return Particle{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	particle, err := parseOccurrence(start)
	if err != nil {
		return Particle{}, err
	}
	particle.ID = p.retain(attributeValue(start, "id"))
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "ref":
				reference, parseErr := p.parseQName(attribute.Value, namespaces)
				if parseErr != nil {
					return Particle{}, parseErr
				}
				particle.GroupRef = reference
			}
		}
	}
	if particle.GroupRef.Local == "" {
		return Particle{}, fmt.Errorf("xsd: group reference has no ref")
	}
	return particle, nil
}

func (p *schemaParser) parseModelGroupDefinition(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (ModelGroupDefinition, error) {
	if err := validateSchemaAttributes(start, "id", "name"); err != nil {
		return ModelGroupDefinition{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	definition := ModelGroupDefinition{ID: p.retain(attributeValue(start, "id"))}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "name":
				definition.Name = p.retain(attribute.Value)
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return ModelGroupDefinition{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return ModelGroupDefinition{}, ErrDTDForbidden
		case xml.StartElement:
			if value.Name.Space == Namespace {
				if value.Name.Local == "annotation" {
					annotation, parseErr := p.parseAnnotation(decoder, value)
					if parseErr != nil {
						return ModelGroupDefinition{}, parseErr
					}
					definition.Annotation = &annotation
				} else if compositor, ok := parseCompositor(value.Name.Local); ok {
					if definition.Content != nil {
						return ModelGroupDefinition{}, fmt.Errorf(
							"xsd: model group definition has multiple compositors",
						)
					}
					group, parseErr := p.parseModelGroup(decoder, value, compositor, namespaces)
					if parseErr != nil {
						return ModelGroupDefinition{}, parseErr
					}
					definition.Content = &group
				} else {
					return ModelGroupDefinition{}, skipUnsupportedElement(decoder, value)
				}
			} else {
				return ModelGroupDefinition{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return definition, nil
			}
		}
	}
}

func (p *schemaParser) parseAttributeGroupDefinition(
	decoder *xml.Decoder,
	start xml.StartElement,
	namespaces map[string]string,
) (AttributeGroup, error) {
	if err := validateSchemaAttributes(start, "id", "name"); err != nil {
		return AttributeGroup{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	definition := AttributeGroup{ID: p.retain(attributeValue(start, "id"))}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "name":
				definition.Name = p.retain(attribute.Value)
			}
		}
	}
	for {
		token, err := p.token(decoder)
		if err != nil {
			return AttributeGroup{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return AttributeGroup{}, ErrDTDForbidden
		case xml.StartElement:
			switch value.Name {
			case xml.Name{Space: Namespace, Local: "annotation"}:
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				definition.Annotation = &parsedAnnotation
			case xml.Name{Space: Namespace, Local: "anyAttribute"}:
				if definition.Wildcard != nil {
					return AttributeGroup{}, fmt.Errorf(
						"xsd: attribute group has multiple attribute wildcards",
					)
				}
				wildcard, parseErr := p.parseWildcard(value)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				annotation, parseErr := p.parseAnnotationChildren(decoder, value)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				wildcard.Annotation = annotation
				definition.Wildcard = &wildcard
			case xml.Name{Space: Namespace, Local: "attribute"}:
				if definition.Wildcard != nil {
					return AttributeGroup{}, fmt.Errorf("xsd: attribute must precede anyAttribute")
				}
				attribute, parseErr := p.parseAttributeUse(value, namespaces)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				definition.Attributes = append(definition.Attributes, attribute)
				inline, annotations, err := p.parseAttributeBody(decoder, value, namespaces)
				if err != nil {
					return AttributeGroup{}, err
				}
				definition.Attributes[len(definition.Attributes)-1].InlineSimpleType = inline
				definition.Attributes[len(definition.Attributes)-1].Annotation = annotations
			case xml.Name{Space: Namespace, Local: "attributeGroup"}:
				if definition.Wildcard != nil {
					return AttributeGroup{}, fmt.Errorf("xsd: attributeGroup must precede anyAttribute")
				}
				reference, parseErr := p.parseAttributeGroupReference(value, namespaces)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				definition.References = append(definition.References, reference)
				annotation, parseErr := p.parseAnnotationChildren(decoder, value)
				if parseErr != nil {
					return AttributeGroup{}, parseErr
				}
				if !p.chargeBytes(len(reference.Namespace)) || !p.chargeBytes(len(reference.Local)) {
					return AttributeGroup{}, p.err
				}
				definition.AttributeGroupReferences = append(
					definition.AttributeGroupReferences,
					AttributeGroupReference{
						ID: p.retain(attributeValue(value, "id")), Ref: reference, Annotation: annotation,
					},
				)
			default:
				return AttributeGroup{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return definition, nil
			}
		}
	}
}

func (p *schemaParser) parseWildcard(start xml.StartElement) (Wildcard, error) {
	if err := validateSchemaAttributes(
		start,
		"id",
		"maxOccurs",
		"minOccurs",
		"namespace",
		"processContents",
	); err != nil {
		return Wildcard{}, err
	}
	wildcard := Wildcard{
		ID:              p.retain(attributeValue(start, "id")),
		Namespaces:      []string{"##any"},
		ProcessContents: ProcessStrict,
	}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "namespace":
				if !p.chargeBytes(len(attribute.Value)) {
					return Wildcard{}, p.err
				}
				wildcard.Namespaces = strings.Fields(attribute.Value)
				if len(wildcard.Namespaces) == 0 {
					return Wildcard{}, fmt.Errorf("xsd: wildcard namespace is empty")
				}
			case "processContents":
				wildcard.ProcessContents = ProcessContents(p.retain(attribute.Value))
				if wildcard.ProcessContents != ProcessStrict &&
					wildcard.ProcessContents != ProcessLax &&
					wildcard.ProcessContents != ProcessSkip {
					return Wildcard{}, fmt.Errorf(
						"xsd: invalid wildcard processContents %q",
						attribute.Value,
					)
				}
			}
		}
	}
	return wildcard, nil
}

func (p *schemaParser) parseAttributeGroupReference(
	start xml.StartElement,
	namespaces map[string]string,
) (QName, error) {
	if err := validateSchemaAttributes(start, "id", "ref"); err != nil {
		return QName{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "ref":
				return p.parseQName(attribute.Value, namespaces)
			}
		}
	}
	return QName{}, fmt.Errorf("xsd: attributeGroup reference has no ref")
}

func parseOccurrence(start xml.StartElement) (Particle, error) {
	particle := Particle{MinOccurs: 1, MaxOccurs: 1}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "minOccurs":
				value, err := strconv.ParseUint(attribute.Value, 10, 64)
				if err != nil {
					return Particle{}, fmt.Errorf("xsd: invalid minOccurs %q", attribute.Value)
				}
				particle.MinOccurs = value
			case "maxOccurs":
				if attribute.Value == "unbounded" {
					particle.Unbounded = true
					particle.MaxOccurs = 0
				} else {
					value, err := strconv.ParseUint(attribute.Value, 10, 64)
					if err != nil {
						return Particle{}, fmt.Errorf("xsd: invalid maxOccurs %q", attribute.Value)
					}
					particle.MaxOccurs = value
				}
			}
		}
	}
	if !particle.Unbounded && particle.MinOccurs > particle.MaxOccurs {
		return Particle{}, fmt.Errorf(
			"xsd: minOccurs %d exceeds maxOccurs %d",
			particle.MinOccurs,
			particle.MaxOccurs,
		)
	}
	return particle, nil
}

func (p *schemaParser) parseAttributeUse(
	start xml.StartElement,
	namespaces map[string]string,
) (AttributeUse, error) {
	if err := validateSchemaAttributes(
		start,
		"default",
		"fixed",
		"form",
		"id",
		"name",
		"ref",
		"type",
		"use",
	); err != nil {
		return AttributeUse{}, err
	}
	namespaces = p.namespaceScope(namespaces, start)
	use := AttributeUse{ID: p.retain(attributeValue(start, "id")), Use: AttributeOptional}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "name":
				use.Name = p.retain(attribute.Value)
			case "ref":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return AttributeUse{}, err
				}
				use.Ref = name
			case "type":
				name, err := p.parseQName(attribute.Value, namespaces)
				if err != nil {
					return AttributeUse{}, err
				}
				use.Type = name
			case "form":
				form, err := parseForm(p.retain(attribute.Value))
				if err != nil {
					return AttributeUse{}, err
				}
				use.Form = form
			case "use":
				use.Use = AttributeUseKind(p.retain(attribute.Value))
				if use.Use != AttributeOptional && use.Use != AttributeRequired &&
					use.Use != AttributeProhibited {
					return AttributeUse{}, fmt.Errorf("xsd: invalid attribute use %q", attribute.Value)
				}
			case "default":
				use.Default = p.retain(attribute.Value)
				use.DefaultSet = true
			case "fixed":
				use.Fixed = p.retain(attribute.Value)
				use.FixedSet = true
			}
		}
	}
	if use.DefaultSet || use.FixedSet {
		use.ValueNamespaces = p.cloneNamespaces(namespaces)
	}
	return use, nil
}

func (p *schemaParser) parseQName(value string, namespaces map[string]string) (QName, error) {
	if value == "" || strings.TrimSpace(value) != value {
		return QName{}, fmt.Errorf("xsd: invalid QName %q", value)
	}
	prefix := ""
	local := value
	if parsedPrefix, parsedLocal, found := strings.Cut(value, ":"); found {
		if parsedPrefix == "" || parsedLocal == "" || strings.Contains(parsedLocal, ":") {
			return QName{}, fmt.Errorf("xsd: invalid QName %q", value)
		}
		prefix = parsedPrefix
		local = parsedLocal
	}
	namespace, ok := namespaces[prefix]
	if prefix != "" && !ok {
		return QName{}, fmt.Errorf("xsd: undeclared QName prefix %q", prefix)
	}
	return QName{Namespace: p.retain(namespace), Local: p.retain(local)}, p.err
}

func parseBoolean(value string) (bool, error) {
	switch value {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, fmt.Errorf("xsd: invalid boolean %q", value)
	}
}

func referenceKind(local string) (ReferenceKind, bool) {
	switch local {
	case "include":
		return ReferenceInclude, true
	case "import":
		return ReferenceImport, true
	case "redefine":
		return ReferenceRedefine, true
	default:
		return "", false
	}
}

func (p *schemaParser) parseSchemaReference(
	kind ReferenceKind,
	documentBase string,
	start xml.StartElement,
) (SchemaReference, error) {
	if err := validateSchemaAttributes(start, "id", "namespace", "schemaLocation"); err != nil {
		return SchemaReference{}, err
	}
	reference := SchemaReference{ID: p.retain(attributeValue(start, "id")), Kind: kind}
	baseURI := documentBase
	for _, attribute := range start.Attr {
		switch attribute.Name.Space {
		case "":
			switch attribute.Name.Local {
			case "namespace":
				reference.Namespace = p.retain(attribute.Value)
			case "schemaLocation":
				reference.Location = p.retain(attribute.Value)
			}
		case "http://www.w3.org/XML/1998/namespace":
			switch attribute.Name.Local {
			case "base":
				resolved, err := p.resolveURI(documentBase, attribute.Value)
				if err != nil {
					return SchemaReference{}, err
				}
				baseURI = resolved
			}
		}
	}
	switch kind {
	case ReferenceInclude, ReferenceRedefine:
		if reference.Location == "" {
			return SchemaReference{}, fmt.Errorf("xsd: %s requires schemaLocation", kind)
		}
	case ReferenceImport:
		// Other values need no handling here.
	}

	if reference.Location != "" {
		resolved, err := p.resolveURI(baseURI, reference.Location)
		if err != nil {
			return SchemaReference{}, err
		}
		reference.URI = resolved
	}

	return reference, nil
}

func (p *schemaParser) resolveURI(base, reference string) (string, error) {
	if !p.admitURIWork(base, reference) {
		return "", p.err
	}
	referenceURI, err := url.Parse(reference)
	if err != nil {
		return "", fmt.Errorf("xsd: invalid URI reference %q: %w", reference, err)
	}
	if base == "" {
		return p.retain(referenceURI.String()), p.err
	}
	baseURI, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("xsd: invalid base URI %q: %w", base, err)
	}

	return p.retain(baseURI.ResolveReference(referenceURI).String()), p.err
}

func (p *schemaParser) parseAnnotationChildren(
	decoder *xml.Decoder,
	start xml.StartElement,
) (*Annotation, error) {
	var annotation *Annotation
	for {
		token, err := p.token(decoder)
		if err != nil {
			return nil, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return nil, ErrDTDForbidden
		case xml.StartElement:
			if value.Name == (xml.Name{Space: Namespace, Local: "annotation"}) {
				parsedAnnotation, parseErr := p.parseAnnotation(decoder, value)
				if parseErr != nil {
					return nil, parseErr
				}
				annotation = &parsedAnnotation
			} else {
				return nil, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return annotation, nil
			}
		}
	}
}

func (p *schemaParser) parseAnnotation(decoder *xml.Decoder, start xml.StartElement) (Annotation, error) {
	if err := validateSchemaAttributes(start, "id"); err != nil {
		return Annotation{}, err
	}
	annotation := Annotation{}
	for _, attribute := range start.Attr {
		if attribute.Name.Space == "" {
			switch attribute.Name.Local {
			case "id":
				annotation.ID = p.retain(attribute.Value)
			}
		}
	}

	for {
		token, err := p.token(decoder)
		if err != nil {
			return Annotation{}, err
		}
		switch value := token.(type) {
		case xml.Directive:
			return Annotation{}, ErrDTDForbidden
		case xml.StartElement:
			switch value.Name {
			case xml.Name{Space: Namespace, Local: "documentation"}:
				documentation, decodeErr := p.decodeDocumentation(decoder, value)
				if decodeErr != nil {
					return Annotation{}, decodeErr
				}
				annotation.Documentation = append(annotation.Documentation, documentation)
			case xml.Name{Space: Namespace, Local: "appinfo"}:
				appInfo, decodeErr := p.decodeAppInfo(decoder, value)
				if decodeErr != nil {
					return Annotation{}, decodeErr
				}
				annotation.AppInformation = append(annotation.AppInformation, appInfo)
			default:
				return Annotation{}, skipUnsupportedElement(decoder, value)
			}
		case xml.EndElement:
			if value.Name == start.Name {
				return annotation, nil
			}
		}
	}
}

func (p *schemaParser) decodeAppInfo(decoder *xml.Decoder, start xml.StartElement) (AppInfo, error) {
	if err := validateSchemaAttributes(start, "id", "source"); err != nil {
		return AppInfo{}, err
	}
	var appInfo AppInfo
	for _, attribute := range start.Attr {
		// Unqualified encoding/xml attribute tags also match foreign namespaces.
		// Extract metadata explicitly so ignored extensions cannot bypass admission
		// or overwrite the standard fields.
		if attribute.Name.Space != "" {
			continue
		}
		switch attribute.Name.Local {
		case "id":
			appInfo.ID = p.retain(attribute.Value)
		case "source":
			appInfo.Source = p.retain(attribute.Value)
		}
		if p.err != nil {
			return AppInfo{}, p.err
		}
	}
	var content struct {
		Inner string `xml:",innerxml"`
	}
	if err := p.admitAnnotationCapture(decoder); err != nil {
		return AppInfo{}, err
	}
	if err := decoder.DecodeElement(&content, &start); err != nil {
		return AppInfo{}, err
	}
	appInfo.Content = content.Inner
	return appInfo, nil
}

func (p *schemaParser) decodeDocumentation(decoder *xml.Decoder, start xml.StartElement) (Documentation, error) {
	if err := validateSchemaAttributes(start, "id", "source"); err != nil {
		return Documentation{}, err
	}
	var documentation Documentation
	for _, attribute := range start.Attr {
		switch attribute.Name.Space {
		case "":
			switch attribute.Name.Local {
			case "id":
				documentation.ID = p.retain(attribute.Value)
			case "source":
				documentation.Source = p.retain(attribute.Value)
			}
		case "http://www.w3.org/XML/1998/namespace":
			switch attribute.Name.Local {
			case "lang":
				documentation.Language = p.retain(attribute.Value)
			}
		}
	}

	var content struct {
		Inner string `xml:",innerxml"`
	}
	if err := p.admitAnnotationCapture(decoder); err != nil {
		return Documentation{}, err
	}
	if err := decoder.DecodeElement(&content, &start); err != nil {
		return Documentation{}, err
	}
	documentation.Markup = content.Inner
	// DecodeElement has already proven that Inner is a well-formed fragment.
	text, err := p.documentationText(content.Inner)
	if err != nil {
		return Documentation{}, err
	}
	documentation.Content = text

	return documentation, nil
}

func (p *schemaParser) documentationText(markup string) (string, error) {
	if !p.chargeBytes(len(markup)) {
		return "", p.err
	}
	decoder := xml.NewDecoder(strings.NewReader("<root>" + markup + "</root>"))
	var content strings.Builder
	for {
		token, err := p.token(decoder)
		if err != nil {
			if err == io.EOF { //nolint:errorlint // xml.Decoder over an in-memory strings.Reader returns io.EOF unwrapped at end of input.
				return p.retain(strings.TrimSpace(content.String())), p.err
			}
			return "", err
		}
		switch value := token.(type) {
		case xml.Directive:
			return "", ErrDTDForbidden
		case xml.CharData:
			if !p.chargeBytes(len(value)) {
				return "", p.err
			}
			content.Write(value)
		}
	}
}

func parseForm(value string) (Form, error) {
	switch Form(value) {
	case FormQualified:
		return FormQualified, nil
	case FormUnqualified:
		return FormUnqualified, nil
	default:
		return "", fmt.Errorf("xsd: invalid form value %q", value)
	}
}

func parseDerivationSet(value string) (DerivationSet, error) {
	if value == "#all" {
		return DerivationSet{all: true}, nil
	}

	set := DerivationSet{values: make(map[Derivation]struct{})}
	for _, field := range strings.Fields(value) {
		derivation := Derivation(field)
		switch derivation {
		case DerivationExtension, DerivationRestriction, DerivationSubstitution,
			DerivationList, DerivationUnion:
			set.values[derivation] = struct{}{}
		default:
			return DerivationSet{}, fmt.Errorf("xsd: invalid derivation %q", field)
		}
	}

	return set, nil
}

func located(decoder *xml.Decoder, systemID string, err error) error {
	line, column := decoder.InputPos()
	return &ParseError{
		Location: Location{
			SystemID: systemID,
			Line:     line,
			Column:   column,
			Offset:   decoder.InputOffset(),
		},
		Err: err,
	}
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}
