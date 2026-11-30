package pack

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// TriBool represents Strong Kleene 3-valued truth values.
type TriBool uint8

const (
	TriFalse TriBool = iota
	TriTrue
	TriUnknown
)

type exprType uint8

const (
	typeBool exprType = iota
	typeString
	typeNumber
)

func (t exprType) String() string {
	switch t {
	case typeBool:
		return "bool"
	case typeString:
		return "string"
	case typeNumber:
		return "number"
	default:
		return "unknown"
	}
}

type tokKind uint8

const (
	tokEOF tokKind = iota
	tokIdent
	tokString
	tokNumber
	tokBool
	tokLParen
	tokRParen
	tokLBrack
	tokRBrack
	tokComma
	tokDot
	tokNot
	tokAnd
	tokOr
	tokEq
	tokNeq
	tokLt
	tokLe
	tokGt
	tokGe
	tokIn
)

type token struct {
	kind tokKind
	text string
	num  float64
	bval bool
}

func tokenizeExpr(src string) ([]token, error) {
	var out []token
	i := 0
	for i < len(src) {
		r := src[i]
		if unicode.IsSpace(rune(r)) {
			i++
			continue
		}
		switch r {
		case '(':
			out = append(out, token{kind: tokLParen, text: "("})
			i++
		case ')':
			out = append(out, token{kind: tokRParen, text: ")"})
			i++
		case '[':
			out = append(out, token{kind: tokLBrack, text: "["})
			i++
		case ']':
			out = append(out, token{kind: tokRBrack, text: "]"})
			i++
		case ',':
			out = append(out, token{kind: tokComma, text: ","})
			i++
		case '.':
			out = append(out, token{kind: tokDot, text: "."})
			i++
		case '!':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{kind: tokNeq, text: "!="})
				i += 2
			} else {
				out = append(out, token{kind: tokNot, text: "!"})
				i++
			}
		case '=':
			if i+1 >= len(src) || src[i+1] != '=' {
				return nil, fmt.Errorf("unexpected '=' at pos %d (use '==')", i)
			}
			out = append(out, token{kind: tokEq, text: "=="})
			i += 2
		case '&':
			if i+1 >= len(src) || src[i+1] != '&' {
				return nil, fmt.Errorf("unexpected '&' at pos %d (use '&&')", i)
			}
			out = append(out, token{kind: tokAnd, text: "&&"})
			i += 2
		case '|':
			if i+1 >= len(src) || src[i+1] != '|' {
				return nil, fmt.Errorf("unexpected '|' at pos %d (use '||')", i)
			}
			out = append(out, token{kind: tokOr, text: "||"})
			i += 2
		case '<':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{kind: tokLe, text: "<="})
				i += 2
			} else {
				out = append(out, token{kind: tokLt, text: "<"})
				i++
			}
		case '>':
			if i+1 < len(src) && src[i+1] == '=' {
				out = append(out, token{kind: tokGe, text: ">="})
				i += 2
			} else {
				out = append(out, token{kind: tokGt, text: ">"})
				i++
			}
		case '"', '\'':
			s, nextIdx, err := scanQuotedString(src, i)
			if err != nil {
				return nil, err
			}
			out = append(out, token{kind: tokString, text: s})
			i = nextIdx
		default:
			if isNumStart(src, i) {
				num, raw, nextIdx, err := scanNumber(src, i)
				if err != nil {
					return nil, err
				}
				out = append(out, token{kind: tokNumber, text: raw, num: num})
				i = nextIdx
				continue
			}
			if isIdentStart(r) {
				j := i + 1
				for j < len(src) && isIdentCont(src[j]) {
					j++
				}
				word := src[i:j]
				switch word {
				case "true":
					out = append(out, token{kind: tokBool, text: word, bval: true})
				case "false":
					out = append(out, token{kind: tokBool, text: word, bval: false})
				case "in":
					out = append(out, token{kind: tokIn, text: word})
				default:
					out = append(out, token{kind: tokIdent, text: word})
				}
				i = j
				continue
			}
			return nil, fmt.Errorf("unexpected character %q at pos %d", r, i)
		}
	}
	out = append(out, token{kind: tokEOF})
	return out, nil
}

func scanQuotedString(src string, start int) (string, int, error) {
	quote := src[start]
	var b strings.Builder
	i := start + 1
	for i < len(src) {
		ch := src[i]
		if ch == '\\' {
			i++
			if i >= len(src) {
				return "", 0, fmt.Errorf("unterminated escape sequence at pos %d", start)
			}
			switch src[i] {
			case '\\', '"', '\'':
				b.WriteByte(src[i])
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			default:
				return "", 0, fmt.Errorf("unsupported escape \\%c at pos %d", src[i], i)
			}
			i++
			continue
		}
		if ch == quote {
			return b.String(), i + 1, nil
		}
		b.WriteByte(ch)
		i++
	}
	return "", 0, fmt.Errorf("unterminated string starting at pos %d", start)
}

func isNumStart(src string, i int) bool {
	if src[i] >= '0' && src[i] <= '9' {
		return true
	}
	return src[i] == '-' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9'
}

func scanNumber(src string, start int) (float64, string, int, error) {
	i := start
	if src[i] == '-' {
		i++
	}
	dots := 0
	for i < len(src) {
		ch := src[i]
		if ch == '.' {
			dots++
			if dots > 1 {
				return 0, "", 0, fmt.Errorf("invalid number at pos %d", start)
			}
			i++
			continue
		}
		if ch < '0' || ch > '9' {
			break
		}
		i++
	}
	raw := src[start:i]
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, "", 0, fmt.Errorf("invalid number %q: %w", raw, err)
	}
	return v, raw, i, nil
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentCont(ch byte) bool {
	return isIdentStart(ch) || (ch >= '0' && ch <= '9')
}

type nodeKind uint8

const (
	nodeLiteral nodeKind = iota
	nodeRef
	nodeNot
	nodeAnd
	nodeOr
	nodeCmp
	nodeIn
)

type astNode struct {
	kind  nodeKind
	op    tokKind
	val   exprVal
	id    string
	field string
	left  *astNode
	right *astNode
	list  []exprVal
}

type exprVal struct {
	typ     exprType
	unknown bool
	b       bool
	s       string
	n       float64
}

// Expr is a compiled, statically type-checked Kleene 3-valued expression.
type Expr struct {
	root *astNode
	refs []string
}

type exprParser struct {
	tokens []token
	pos    int
	qTypes map[string]string
	refs   map[string]struct{}
}

// CompileExpr parses src and statically type-checks it against declared question types.
func CompileExpr(src string, qTypes map[string]string) (*Expr, error) {
	tokens, err := tokenizeExpr(src)
	if err != nil {
		return nil, err
	}
	p := &exprParser{
		tokens: tokens,
		qTypes: qTypes,
		refs:   make(map[string]struct{}),
	}
	root, rtype, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q", p.peek().text)
	}
	if rtype != typeBool {
		return nil, fmt.Errorf("expression must evaluate to bool, got %s", rtype)
	}
	refs := make([]string, 0, len(p.refs))
	for id := range p.refs {
		refs = append(refs, id)
	}
	slices.Sort(refs)
	return &Expr{root: root, refs: refs}, nil
}

// ReferencedIDs returns sorted question IDs referenced by e.
func (e *Expr) ReferencedIDs() []string {
	if e == nil {
		return nil
	}
	return slices.Clone(e.refs)
}

func (p *exprParser) peek() token {
	return p.tokens[p.pos]
}

func (p *exprParser) advance() token {
	t := p.tokens[p.pos]
	p.pos++
	return t
}

func (p *exprParser) parseOr() (*astNode, exprType, error) {
	left, ltype, err := p.parseAnd()
	if err != nil {
		return nil, 0, err
	}
	for p.peek().kind == tokOr {
		p.advance()
		right, rtype, err := p.parseAnd()
		if err != nil {
			return nil, 0, err
		}
		if ltype != typeBool || rtype != typeBool {
			return nil, 0, fmt.Errorf("operator || requires bool operands, got %s and %s", ltype, rtype)
		}
		left = &astNode{kind: nodeOr, left: left, right: right}
	}
	return left, ltype, nil
}

func (p *exprParser) parseAnd() (*astNode, exprType, error) {
	left, ltype, err := p.parseCmp()
	if err != nil {
		return nil, 0, err
	}
	for p.peek().kind == tokAnd {
		p.advance()
		right, rtype, err := p.parseCmp()
		if err != nil {
			return nil, 0, err
		}
		if ltype != typeBool || rtype != typeBool {
			return nil, 0, fmt.Errorf("operator && requires bool operands, got %s and %s", ltype, rtype)
		}
		left = &astNode{kind: nodeAnd, left: left, right: right}
	}
	return left, ltype, nil
}

func (p *exprParser) parseCmp() (*astNode, exprType, error) {
	left, ltype, err := p.parseUnary()
	if err != nil {
		return nil, 0, err
	}
	op := p.peek().kind
	switch op {
	case tokEq, tokNeq, tokLt, tokLe, tokGt, tokGe:
		p.advance()
		right, rtype, err := p.parseUnary()
		if err != nil {
			return nil, 0, err
		}
		if ltype != rtype {
			return nil, 0, fmt.Errorf("type mismatch in %s comparison: %s vs %s", tokenOpName(op), ltype, rtype)
		}
		if (op == tokLt || op == tokLe || op == tokGt || op == tokGe) && ltype != typeNumber {
			return nil, 0, fmt.Errorf("ordering operator %s requires number operands, got %s", tokenOpName(op), ltype)
		}
		return &astNode{kind: nodeCmp, op: op, left: left, right: right}, typeBool, nil
	case tokIn:
		p.advance()
		if p.peek().kind != tokLBrack {
			return nil, 0, fmt.Errorf("expected '[' after 'in', got %q", p.peek().text)
		}
		p.advance()
		var list []exprVal
		for {
			lit, err := p.parseLiteral()
			if err != nil {
				return nil, 0, err
			}
			if lit.typ != ltype {
				return nil, 0, fmt.Errorf("'in' list element type %s does not match %s operand", lit.typ, ltype)
			}
			list = append(list, lit)
			if p.peek().kind == tokComma {
				p.advance()
				continue
			}
			break
		}
		if p.peek().kind != tokRBrack {
			return nil, 0, fmt.Errorf("expected ']' after 'in' list, got %q", p.peek().text)
		}
		p.advance()
		if len(list) == 0 {
			return nil, 0, fmt.Errorf("'in' list must contain at least one element")
		}
		return &astNode{kind: nodeIn, left: left, list: list}, typeBool, nil
	default:
		return left, ltype, nil
	}
}

func (p *exprParser) parseLiteral() (exprVal, error) {
	t := p.advance()
	switch t.kind {
	case tokString:
		return exprVal{typ: typeString, s: t.text}, nil
	case tokNumber:
		return exprVal{typ: typeNumber, n: t.num}, nil
	case tokBool:
		return exprVal{typ: typeBool, b: t.bval}, nil
	default:
		return exprVal{}, fmt.Errorf("expected literal in 'in [...]' list, got %q", t.text)
	}
}

func (p *exprParser) parseUnary() (*astNode, exprType, error) {
	if p.peek().kind == tokNot {
		p.advance()
		sub, stype, err := p.parseUnary()
		if err != nil {
			return nil, 0, err
		}
		if stype != typeBool {
			return nil, 0, fmt.Errorf("operator ! requires bool operand, got %s", stype)
		}
		return &astNode{kind: nodeNot, left: sub}, typeBool, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (*astNode, exprType, error) {
	t := p.advance()
	switch t.kind {
	case tokLParen:
		inner, itype, err := p.parseOr()
		if err != nil {
			return nil, 0, err
		}
		if p.peek().kind != tokRParen {
			return nil, 0, fmt.Errorf("expected ')', got %q", p.peek().text)
		}
		p.advance()
		return inner, itype, nil
	case tokBool:
		return &astNode{kind: nodeLiteral, val: exprVal{typ: typeBool, b: t.bval}}, typeBool, nil
	case tokString:
		return &astNode{kind: nodeLiteral, val: exprVal{typ: typeString, s: t.text}}, typeString, nil
	case tokNumber:
		return &astNode{kind: nodeLiteral, val: exprVal{typ: typeNumber, n: t.num}}, typeNumber, nil
	case tokIdent:
		qType, ok := p.qTypes[t.text]
		if !ok {
			return nil, 0, fmt.Errorf("unknown question id %q", t.text)
		}
		p.refs[t.text] = struct{}{}
		field := ""
		if p.peek().kind == tokDot {
			p.advance()
			ft := p.advance()
			if ft.kind != tokIdent {
				return nil, 0, fmt.Errorf("expected accessor field after '%s.', got %q", t.text, ft.text)
			}
			field = ft.text
		}
		typ, err := resolveRefType(t.text, qType, field)
		if err != nil {
			return nil, 0, err
		}
		return &astNode{kind: nodeRef, id: t.text, field: field}, typ, nil
	default:
		return nil, 0, fmt.Errorf("unexpected token %q", t.text)
	}
}

func resolveRefType(id, qType, field string) (exprType, error) {
	if field == "" {
		switch qType {
		case "noul":
			return typeBool, nil
		case "choice":
			return typeString, nil
		case "score":
			return typeNumber, nil
		case "span":
			return 0, fmt.Errorf("bare span question %q cannot be compared; use %s.uncertain or %s.skipped", id, id, id)
		default:
			return 0, fmt.Errorf("question %q has unsupported type %q", id, qType)
		}
	}
	switch field {
	case "uncertain", "skipped", "refused":
		return typeBool, nil
	case "confidence", "margin":
		return typeNumber, nil
	case "p":
		if qType != "noul" {
			return 0, fmt.Errorf("accessor .p is only valid on noul questions (%q is %s)", id, qType)
		}
		return typeNumber, nil
	default:
		return 0, fmt.Errorf("unknown accessor %q on question %q", "."+field, id)
	}
}

func tokenOpName(k tokKind) string {
	switch k {
	case tokEq:
		return "=="
	case tokNeq:
		return "!="
	case tokLt:
		return "<"
	case tokLe:
		return "<="
	case tokGt:
		return ">"
	case tokGe:
		return ">="
	default:
		return ""
	}
}

// Eval evaluates the boolean expression under Strong Kleene 3-valued logic.
func (e *Expr) Eval(answers map[string]AnswerView) TriBool {
	if e == nil || e.root == nil {
		return TriTrue
	}
	v := evalNode(e.root, answers)
	if v.unknown {
		return TriUnknown
	}
	if v.b {
		return TriTrue
	}
	return TriFalse
}

func evalNode(n *astNode, answers map[string]AnswerView) exprVal {
	switch n.kind {
	case nodeLiteral:
		return n.val
	case nodeRef:
		return evalRef(n.id, n.field, answers)
	case nodeNot:
		sub := evalNode(n.left, answers)
		if sub.unknown {
			return exprVal{typ: typeBool, unknown: true}
		}
		return exprVal{typ: typeBool, b: !sub.b}
	case nodeAnd:
		lv := evalNode(n.left, answers)
		rv := evalNode(n.right, answers)
		if (!lv.unknown && !lv.b) || (!rv.unknown && !rv.b) {
			return exprVal{typ: typeBool, b: false}
		}
		if lv.unknown || rv.unknown {
			return exprVal{typ: typeBool, unknown: true}
		}
		return exprVal{typ: typeBool, b: true}
	case nodeOr:
		lv := evalNode(n.left, answers)
		rv := evalNode(n.right, answers)
		if (!lv.unknown && lv.b) || (!rv.unknown && rv.b) {
			return exprVal{typ: typeBool, b: true}
		}
		if lv.unknown || rv.unknown {
			return exprVal{typ: typeBool, unknown: true}
		}
		return exprVal{typ: typeBool, b: false}
	case nodeCmp:
		lv := evalNode(n.left, answers)
		rv := evalNode(n.right, answers)
		if lv.unknown || rv.unknown {
			return exprVal{typ: typeBool, unknown: true}
		}
		return exprVal{typ: typeBool, b: compareVals(n.op, lv, rv)}
	case nodeIn:
		lv := evalNode(n.left, answers)
		if lv.unknown {
			return exprVal{typ: typeBool, unknown: true}
		}
		for _, item := range n.list {
			if compareVals(tokEq, lv, item) {
				return exprVal{typ: typeBool, b: true}
			}
		}
		return exprVal{typ: typeBool, b: false}
	default:
		return exprVal{typ: typeBool, unknown: true}
	}
}

func evalRef(id, field string, answers map[string]AnswerView) exprVal {
	ans, ok := answers[id]
	if field != "" {
		switch field {
		case "uncertain":
			return exprVal{typ: typeBool, b: ok && ans.Uncertain}
		case "skipped":
			return exprVal{typ: typeBool, b: ok && ans.Skipped}
		case "refused":
			return exprVal{typ: typeBool, b: ok && ans.Refused}
		case "confidence":
			v := 0.0
			if ok && ans.Confidence != nil {
				v = *ans.Confidence
			}
			return exprVal{typ: typeNumber, n: v}
		case "margin":
			v := 0.0
			if ok && ans.Top2Margin != nil {
				v = *ans.Top2Margin
			}
			return exprVal{typ: typeNumber, n: v}
		case "p":
			v := 0.0
			if ok && !ans.Skipped && !ans.Refused && ans.Noul != nil {
				v = *ans.Noul
			}
			return exprVal{typ: typeNumber, n: v}
		}
	}

	if !ok || ans.Uncertain || ans.Skipped || ans.Refused {
		return exprVal{unknown: true}
	}
	switch ans.Type {
	case "noul":
		if ans.Noul == nil || *ans.Noul == 0.5 {
			return exprVal{unknown: true}
		}
		return exprVal{typ: typeBool, b: *ans.Noul > 0.5}
	case "choice":
		if ans.Choice == "" {
			return exprVal{unknown: true}
		}
		return exprVal{typ: typeString, s: ans.Choice}
	case "score":
		if ans.Score == nil {
			return exprVal{unknown: true}
		}
		return exprVal{typ: typeNumber, n: *ans.Score}
	default:
		return exprVal{unknown: true}
	}
}

func compareVals(op tokKind, l, r exprVal) bool {
	switch l.typ {
	case typeBool:
		if op == tokEq {
			return l.b == r.b
		}
		return l.b != r.b
	case typeString:
		if op == tokEq {
			return l.s == r.s
		}
		return l.s != r.s
	case typeNumber:
		switch op {
		case tokEq:
			return l.n == r.n
		case tokNeq:
			return l.n != r.n
		case tokLt:
			return l.n < r.n
		case tokLe:
			return l.n <= r.n
		case tokGt:
			return l.n > r.n
		case tokGe:
			return l.n >= r.n
		}
	}
	return false
}
