package domainconstruct

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/buildssa"

	"github.com/stolostron/ocm-fleet/tools/golangci-lint/diagnostic"
)

// SerializationAnalyzer checks declared codecs at serialization boundaries and
// keeps snapshots recursively free of constructor-protected domain values.
var SerializationAnalyzer = &analysis.Analyzer{
	Name:     "domainserialization",
	Doc:      "require explicit domain serialization contracts and plain snapshots",
	Requires: []*analysis.Analyzer{Analyzer, contractsAnalyzer, buildssa.Analyzer},
	Run:      runSerialization,
}

type serializationChecker struct {
	pass         *analysis.Pass
	policies     policySet
	contracts    *contractSet
	calls        map[token.Pos]*ast.CallExpr
	reported     map[serializationReport]bool
	jsonShape    jsonFieldCache
	callPosition token.Pos
}

type serializationReport struct {
	pos                      token.Pos
	rule, operation, message string
}

type encodingOperand struct {
	node                   ast.Node
	codec, operation, path string
	use                    valueUse
	defaultJSONDecode      bool
	defaultSQLScan         bool
	assertion              *payloadAssertion
}

func newEncodingOperand(node ast.Node, boundary codecBoundary, operation string) encodingOperand {
	operand := encodingOperand{
		node: node, codec: boundary.Codec, operation: operation,
		defaultJSONDecode: boundary.DefaultJSONDecode && operation == "decode",
		defaultSQLScan:    boundary.DefaultSQLScan && operation == "decode",
	}
	if operand.defaultJSONDecode || operation == "encode" && boundary.DefaultJSONEncode {
		operand.use = jsonFields
	}
	return operand
}

func (operand encodingOperand) forType(t types.Type) encodingOperand {
	if operand.operation == "encode" {
		operand.use = jsonUseForType(t, operand.use)
	}
	if operand.defaultJSONDecode && operand.use.json() && hasJSONDecoder(t) {
		// The hook owns field selection and can inspect existing payloads.
		operand.use, operand.defaultJSONDecode = wholeValue, false
	}
	return operand
}

type serializationProblem struct {
	typ    types.Type
	path   string
	codec  string
	reason string
}

type encodingVisit struct {
	typ   types.Type
	codec string
	use   valueUse
}

func runSerialization(pass *analysis.Pass) (any, error) {
	c := &serializationChecker{
		pass: pass, policies: pass.ResultOf[Analyzer].(policySet), contracts: pass.ResultOf[contractsAnalyzer].(*contractSet),
		calls: make(map[token.Pos]*ast.CallExpr), reported: make(map[serializationReport]bool),
	}
	for _, finding := range c.contracts.boundaryDiagnostics {
		pass.Report(finding)
	}
	for _, file := range pass.Files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.TypeSpec:
				if object, ok := pass.TypesInfo.Defs[node.Name].(*types.TypeName); ok {
					if p := c.policies[object]; p != nil {
						c.checkDeclaration(node, p)
					}
				}
			case *ast.CallExpr:
				c.calls[node.Lparen] = node
				c.checkCall(node)
			}
			return true
		})
	}
	c.checkBoxedCalls()
	return nil, nil
}

func (c *serializationChecker) checkDeclaration(node *ast.TypeSpec, p *policy) {
	invalid := func(reason, message string) {
		c.report(node, "invalid-policy", "declaration", reason, message, p.typ, "")
	}
	if p.fact.Snapshot {
		if len(p.fact.Constructors)+len(p.fact.Serialization) != 0 {
			invalid("snapshot-domain-policy", "a snapshot cannot also declare domain constructors or native serialization")
			return
		}
		if problem := c.snapshotProblem(p.typ, make(map[types.Type]bool)); problem != nil {
			if problem.reason == "unexported-snapshot-field" {
				c.report(node, "snapshot-unexported-field", "snapshot", problem.reason,
					fmt.Sprintf("snapshot %s has an unexported field at path %s", p.name, problem.path), problem.typ, problem.path)
			} else {
				c.report(node, "snapshot-domain-value", "snapshot", problem.reason,
					fmt.Sprintf("snapshot %s at path %s contains %s; snapshots must contain plain data, without domain values", p.name, problem.path, typeName(problem.typ)),
					problem.typ, problem.path)
			}
		}
	}
	seen := make(map[string]bool)
	for _, codec := range p.fact.Serialization {
		if !knownCodec(codec) {
			invalid("unknown-codec", fmt.Sprintf("unknown serialization codec %s", codec))
			continue
		}
		if seen[codec] {
			invalid("duplicate-codec", fmt.Sprintf("declare %s serialization only once", codec))
			continue
		}
		seen[codec] = true
		if len(p.fact.Constructors) == 0 {
			invalid("constructors-required", "domain:serialization requires domain:constructors")
			continue
		}
		if !supportsNativeDecode(p.typ, codec) {
			invalid("decoder-required", fmt.Sprintf("%s serialization requires a pointer %s method with the standard decoding signature", codec, decoderMethod(codec)))
			continue
		}
		if !supportsNativeEncode(p.typ, codec) {
			invalid("encoder-required", fmt.Sprintf("%s serialization requires a value %s method with the standard encoding signature", codec, encoderMethod(codec)))
		}
	}
}

func (c *serializationChecker) checkCall(call *ast.CallExpr) {
	c.callPosition = call.Lparen
	defer func() { c.callPosition = token.NoPos }()
	function := callFunction(c.pass.TypesInfo, call)
	for _, boundary := range c.contracts.boundariesFor(function, c.policies) {
		for _, selection := range []struct {
			indices   []int
			operation string
		}{{boundary.Encode, "encode"}, {boundary.Decode, "decode"}} {
			for _, index := range selection.indices {
				if index == -1 {
					receiver := callParameter(c.pass.TypesInfo, call, index)
					if receiver.expression != nil {
						c.checkType(newEncodingOperand(receiver.expression, boundary, selection.operation), receiver.actual)
					}
					continue
				}
				for _, argument := range c.arguments(call, function, index) {
					c.checkExpression(argument, newEncodingOperand(argument, boundary, selection.operation))
				}
			}
		}
		signature, _ := c.pass.TypesInfo.TypeOf(call.Fun).(*types.Signature)
		if signature != nil {
			for _, index := range boundary.Results {
				if index < signature.Results().Len() {
					c.checkType(newEncodingOperand(call, boundary, "result"), signature.Results().At(index).Type())
				}
			}
		}
		if identifier := calledIdentifier(call.Fun); identifier != nil {
			instance := c.pass.TypesInfo.Instances[identifier]
			for _, index := range boundary.TypeParameters {
				if index < instance.TypeArgs.Len() {
					c.checkType(newEncodingOperand(call, boundary, "type-argument"), instance.TypeArgs.At(index))
				}
			}
		}
	}
}

func calledIdentifier(expression ast.Expr) *ast.Ident {
	switch expression := expression.(type) {
	case *ast.Ident:
		return expression
	case *ast.SelectorExpr:
		return expression.Sel
	case *ast.IndexExpr:
		return calledIdentifier(expression.X)
	case *ast.IndexListExpr:
		return calledIdentifier(expression.X)
	}
	return nil
}

func (c *serializationChecker) arguments(call *ast.CallExpr, function *types.Func, index int) []ast.Expr {
	if index == -1 {
		if receiver := callParameter(c.pass.TypesInfo, call, index); receiver.expression != nil {
			return []ast.Expr{receiver.expression}
		}
		return nil
	}
	signature := function.Type().(*types.Signature)
	offset := 0
	if selector, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr); ok {
		if selection := c.pass.TypesInfo.Selections[selector]; selection != nil && selection.Kind() == types.MethodExpr {
			offset = 1
		}
	}
	argument := index + offset
	if argument >= len(call.Args) {
		return nil
	}
	if signature.Variadic() && index == signature.Params().Len()-1 {
		return call.Args[argument:]
	}
	return call.Args[argument : argument+1]
}

func (c *serializationChecker) checkExpression(expression ast.Expr, operand encodingOperand) {
	// Explicit boxing preserves the concrete type at this source boundary.
	if call, ok := ast.Unparen(expression).(*ast.CallExpr); ok && c.pass.TypesInfo.Types[call.Fun].IsType() && len(call.Args) == 1 {
		if _, boxed := c.pass.TypesInfo.TypeOf(call).Underlying().(*types.Interface); boxed {
			operand.node = call.Args[0]
			c.checkExpression(call.Args[0], operand)
			return
		}
	}
	c.checkType(operand, c.pass.TypesInfo.TypeOf(expression))
}

func (c *serializationChecker) checkType(operand encodingOperand, t types.Type) {
	if t == nil {
		return
	}
	if problem := c.encodingProblem(t, operand, make(map[encodingVisit]bool)); problem != nil {
		problem.path = fieldPath(operand.path, problem.path)
		path := ""
		if problem.path != "" {
			path = "at path " + problem.path + ": "
		}
		if problem.reason == "json-string-map-key" {
			c.report(operand.node, "unsupported-codec", operand.operation, problem.reason,
				fmt.Sprintf("%s%s needs a plain string map key for a checked JSON round trip", path, typeName(problem.typ)),
				problem.typ, problem.path)
			return
		}
		if problem.reason == "json-short-array" {
			c.report(operand.node, "unsupported-codec", operand.operation, problem.reason,
				fmt.Sprintf("%sdefault JSON decoding can clear required array elements of type %s", path, typeName(problem.typ)),
				problem.typ, problem.path)
			return
		}
		if problem.reason == "json-promoted-decoder" {
			c.report(operand.node, "unsupported-codec", operand.operation, problem.reason,
				fmt.Sprintf("%sdefault JSON decoding can bypass the decoder of embedded %s", path, typeName(problem.typ)),
				problem.typ, problem.path)
			return
		}
		if problem.reason == "json-byte-slice" {
			c.report(operand.node, "unsupported-codec", operand.operation, problem.reason,
				fmt.Sprintf("%sdefault JSON decoding can bypass %s validation for base64 slice values; use a checked slice decoder", path, typeName(problem.typ)),
				problem.typ, problem.path)
			return
		}
		if problem.reason == "json-defined-pointer" || problem.reason == "sql-defined-pointer" {
			decoder := "default JSON decoding"
			if problem.reason == "sql-defined-pointer" {
				decoder = "SQL Scan"
			}
			c.report(operand.node, "unsupported-codec", operand.operation, problem.reason,
				fmt.Sprintf("%s%s can bypass %s validation through a defined pointer; pass a pointer to the domain value directly", path, decoder, typeName(problem.typ)),
				problem.typ, problem.path)
			return
		}
		c.report(operand.node, "unsupported-codec", operand.operation, "codec-not-declared",
			fmt.Sprintf("%s%s does not declare %s serialization; use a snapshot or declare a checked native round trip", path, typeName(problem.typ), problem.codec),
			problem.typ, problem.path)
	}
}

func (c *serializationChecker) encodingProblem(t types.Type, operand encodingOperand, seen map[encodingVisit]bool) *serializationProblem {
	operand = operand.forType(t)
	codec := operand.codec
	visit := encodingVisit{t, codec, operand.use}
	if seen[visit] {
		return nil
	}
	seen[visit] = true
	if optionalPayload(t) != nil {
		// Private optional storage is not a wire representation. In
		// particular, encoding/json would silently omit both private fields.
		return &serializationProblem{typ: t, codec: codec}
	}
	if p := c.policies.lookup(t); p != nil {
		if p.supports(codec) {
			return nil
		}
		return &serializationProblem{typ: t, codec: codec}
	}
	switch shape := t.Underlying().(type) {
	case *types.Pointer:
		_, indirect := shape.Elem().Underlying().(*types.Pointer)
		if !indirect && (operand.defaultJSONDecode || operand.defaultSQLScan) && isDefinedPointer(t) && c.policies.lookup(shape.Elem()).supports(codec) {
			reason := "json-defined-pointer"
			if operand.defaultSQLScan {
				reason = "sql-defined-pointer"
			}
			return &serializationProblem{typ: shape.Elem(), codec: codec, reason: reason}
		}
		return c.encodingProblem(shape.Elem(), operand, seen)
	case *types.Slice:
		if operand.defaultJSONDecode && c.policies.lookup(shape.Elem()) != nil {
			// The default base64 path writes uint8 elements directly without
			// calling their decoders. A slice-level hook can intercept it.
			if basic, ok := shape.Elem().Underlying().(*types.Basic); ok && basic.Kind() == types.Uint8 {
				return &serializationProblem{typ: shape.Elem(), codec: codec, reason: "json-byte-slice"}
			}
		}
		return c.encodingProblem(shape.Elem(), operand, seen)
	case *types.Array:
		if shape.Len() == 0 && operand.use.json() {
			return nil
		}
		if problem := c.encodingProblem(shape.Elem(), operand, seen); problem != nil {
			return problem
		}
		if operand.defaultJSONDecode {
			work := workBudget(maxInferenceWork)
			return c.clearedJSONElement(shape.Elem(), &work)
		}
		return nil
	case *types.Map:
		key := operand
		defaultJSONKeys := codec == "json" && operand.use.json()
		if defaultJSONKeys {
			key.codec, key.use = "text", wholeValue
			if operand.defaultJSONDecode {
				keyPointer := types.NewPointer(shape.Key())
				// Text unmarshaling admits the key to hook dispatch. Once in
				// that path, JSON unmarshaling takes precedence.
				if hasJSONDecodeMethod(keyPointer, "UnmarshalText") {
					key.defaultJSONDecode = false
					if hasJSONDecodeMethod(keyPointer, "UnmarshalJSON") {
						key.codec = "json"
					}
				}
			}
		}
		if problem := c.encodingProblem(shape.Key(), key, seen); problem != nil {
			problem.path = fieldPath("[key]", problem.path)
			return problem
		}
		if defaultJSONKeys && c.policies.lookup(shape.Key()) != nil {
			if key, basic := shape.Key().Underlying().(*types.Basic); basic && key.Info()&types.IsString != 0 {
				return &serializationProblem{typ: shape.Key(), path: "[key]", codec: codec, reason: "json-string-map-key"}
			}
		}
		return c.encodingProblem(shape.Elem(), operand, seen)
	case *types.Struct:
		if standardPlainType(t) {
			return nil
		}
		if operand.use.json() {
			if field := c.jsonShape.selection(t).promotedOptional; field != nil {
				return &serializationProblem{typ: field.field.Type(), path: field.path, codec: codec}
			}
		}
		for selected := range c.jsonShape.fields(t, operand.use.json()) {
			if problem := c.promotedCodecProblem(shape, selected, operand); problem != nil {
				return problem
			}
			field := operand
			field.use = operand.use.forField(selected)
			if problem := c.encodingProblem(selected.field.Type(), field, seen); problem != nil {
				problem.path = fieldPath(selected.path, problem.path)
				return problem
			}
		}
	}
	return nil
}

// A short JSON array zeroes trailing slots, including inline fields that the
// default decoder would otherwise skip. Nil references and absent optionals
// carry no payload.
func (c *serializationChecker) clearedJSONElement(t types.Type, work *workBudget) *serializationProblem {
	if !work.take() {
		return nil
	}
	t = exactOperandType(t)
	shape := t.Underlying()
	if _, pointer := shape.(*types.Pointer); pointer || optionalPayload(t) != nil {
		return nil
	}
	if policy := c.policies.lookup(t); policy != nil && !policy.fact.ZeroValid {
		return &serializationProblem{typ: t, codec: "json", reason: "json-short-array"}
	}
	switch shape := shape.(type) {
	case *types.Struct:
		for field := range c.jsonShape.fields(t, false) {
			if work.exhausted() {
				break
			}
			if problem := c.clearedJSONElement(field.field.Type(), work); problem != nil {
				problem.path = fieldPath(field.path, problem.path)
				return problem
			}
		}
	case *types.Array:
		if shape.Len() != 0 {
			if problem := c.clearedJSONElement(shape.Elem(), work); problem != nil {
				problem.path = fieldPath("[0]", problem.path)
				return problem
			}
		}
	}
	return nil
}

func hasJSONDecoder(t types.Type) bool {
	// encoding/json takes the address of a named non-pointer value when
	// looking for pointer-receiver methods on a nested destination.
	if _, named := types.Unalias(t).(*types.Named); named {
		if _, pointer := t.Underlying().(*types.Pointer); !pointer {
			t = types.NewPointer(t)
		}
	}
	return hasJSONDecodeMethod(t, "UnmarshalJSON") || hasJSONDecodeMethod(t, "UnmarshalText")
}

func hasJSONDecodeMethod(t types.Type, name string) bool {
	method := codecMethod(t, name, false)
	return method != nil && validDecoderSignature(method.Type().(*types.Signature), "json")
}

// A defined pointer type does not inherit the methods of its underlying
// pointer. An alias for an ordinary pointer retains that pointer's methods.
func isDefinedPointer(t types.Type) bool {
	_, pointer := t.Underlying().(*types.Pointer)
	_, ordinary := types.Unalias(t).(*types.Pointer)
	return pointer && !ordinary
}

func (c *serializationChecker) promotedCodecProblem(shape *types.Struct, selected structField, operand encodingOperand) *serializationProblem {
	var path string
	for _, index := range selected.indices[:len(selected.indices)-1] {
		field := shape.Field(index)
		path = fieldPath(path, field.Name())
		if p := c.policies.lookup(field.Type()); p != nil {
			if !p.supports(operand.codec) {
				return &serializationProblem{typ: field.Type(), path: path, codec: operand.codec}
			}
			if operand.defaultJSONDecode {
				return &serializationProblem{typ: field.Type(), path: path, codec: operand.codec, reason: "json-promoted-decoder"}
			}
		}
		shape = compositeShape(field.Type()).(*types.Struct)
	}
	return nil
}

func (c *serializationChecker) snapshotProblem(t types.Type, seen map[types.Type]bool) *serializationProblem {
	if seen[t] {
		return nil
	}
	seen[t] = true
	if optionalPayload(t) != nil {
		return &serializationProblem{typ: t, reason: "optional-in-snapshot"}
	}
	if c.policies.lookup(t) != nil {
		return &serializationProblem{typ: t, reason: "domain-value-in-snapshot"}
	}
	if standardPlainType(t) {
		return nil
	}
	switch shape := t.Underlying().(type) {
	case *types.Pointer:
		return c.snapshotProblem(shape.Elem(), seen)
	case *types.Slice:
		return c.snapshotProblem(shape.Elem(), seen)
	case *types.Array:
		return c.snapshotProblem(shape.Elem(), seen)
	case *types.Map:
		if problem := c.snapshotProblem(shape.Key(), seen); problem != nil {
			problem.path = fieldPath("[key]", problem.path)
			return problem
		}
		return c.snapshotProblem(shape.Elem(), seen)
	case *types.Struct:
		for field := range shape.Fields() {
			if !field.Exported() {
				return &serializationProblem{typ: field.Type(), path: field.Name(), reason: "unexported-snapshot-field"}
			}
			if problem := c.snapshotProblem(field.Type(), seen); problem != nil {
				problem.path = fieldPath(field.Name(), problem.path)
				return problem
			}
		}
		return nil
	case *types.Basic:
		if shape.Kind() != types.UnsafePointer {
			return nil
		}
	}
	return &serializationProblem{typ: t, reason: "non-data-snapshot-field"}
}

func standardPlainType(t types.Type) bool {
	named := domainType(t)
	return named != nil && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "time" && named.Obj().Name() == "Time"
}

func (c *serializationChecker) report(node ast.Node, rule, operation, reason, message string, t types.Type, path string) {
	pos := serializationPosition(node)
	identity := pos
	if c.callPosition.IsValid() {
		identity = c.callPosition
	}
	key := serializationReport{identity, rule, operation, message}
	if c.reported[key] {
		return
	}
	c.reported[key] = true
	c.pass.Report((diagnostic.Finding{
		Rule: "domainserialization." + rule, Certainty: diagnostic.Known,
		Operation: operation, Reason: reason, Value: expressionText(c.pass.Fset, node),
		Type: typeIdentity(t), Path: path, Pos: pos, Message: message,
	}).Diagnostic())
}
