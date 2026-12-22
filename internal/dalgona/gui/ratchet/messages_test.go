package ratchet

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	formatVerb      = regexp.MustCompile(`%[-+# 0-9.*\[\]]*[%a-zA-Z]`)
	proseWord       = regexp.MustCompile(`\p{L}[\p{L}\p{M}]+`)
	proseBreak      = regexp.MustCompile(`[\s\p{Z}!?…]|[.:]$`)
	unspaced        = regexp.MustCompile(`[\p{Han}\p{Hiragana}\p{Katakana}\p{Hangul}]`)
	measure         = regexp.MustCompile(`^# ?(?:[kKMG]i?B|B|ms|s|px|dp|sp)$`)
	qualifiedPrefix = regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z_0-9]*\.){2,}$`)
)

func literalText(expr ast.Expr) string {
	lit, ok := ast.Unparen(expr).(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return ""
	}
	text, _ := strconv.Unquote(lit.Value)
	return text
}

func authoredText(text string) bool {
	if qualifiedPrefix.MatchString(text) {
		return false
	}
	if strings.Contains(text, "%") {
		text = formatVerb.ReplaceAllString(text, "#")
		if measure.MatchString(text) {
			return false
		}
	}
	return unspaced.MatchString(text) || proseWord.MatchString(text) && proseBreak.MatchString(text)
}

func (s source) joinsText(n ast.Node) bool {
	switch x := n.(type) {
	case *ast.BinaryExpr:
		return x.Op == token.ADD
	case *ast.AssignStmt:
		return x.Tok == token.ADD_ASSIGN
	case *ast.CallExpr:
		if s.names(x.Fun, "fmt", "Sprintf") || s.names(x.Fun, "fmt", "Sprint") || s.names(x.Fun, "strings", "Join") {
			return true
		}
		_, _, ok := s.replaceTemplate(x)
		return ok
	}
	return false
}

func (s source) replaceTemplate(call *ast.CallExpr) (string, []ast.Expr, bool) {
	if dir, _, _ := strings.Cut(s.path, "/"); dir == "messages" {
		return "", nil, false
	}
	template, pairs, ok := s.replaceOperands(call)
	if !ok {
		return "", nil, false
	}
	text, ok := s.staticText(template)
	return text, pairs, ok
}

func (s source) replaceOperands(call *ast.CallExpr) (ast.Expr, []ast.Expr, bool) {
	if s.names(call.Fun, "strings", "Replace") && len(call.Args) == 4 || s.names(call.Fun, "strings", "ReplaceAll") && len(call.Args) == 3 {
		return call.Args[0], call.Args[1:3], true
	}
	return s.replacerOperands(call)
}

func (s source) replacerOperands(call *ast.CallExpr) (ast.Expr, []ast.Expr, bool) {
	method, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || method.Sel.Name != "Replace" || len(call.Args) != 1 {
		return nil, nil, false
	}
	replacer, ok := ast.Unparen(method.X).(*ast.CallExpr)
	if !ok || !s.names(replacer.Fun, "strings", "NewReplacer") {
		return nil, nil, false
	}
	pairs := replacer.Args
	if replacer.Ellipsis.IsValid() {
		pairs = nil
	}
	return call.Args[0], pairs, true
}

func (s source) nestedJoin(parents []ast.Node) bool {
	for _, parent := range slices.Backward(parents) {
		if _, ok := parent.(*ast.ParenExpr); ok {
			continue
		}
		if s.joinsText(parent) {
			return true
		}
		call, ok := parent.(*ast.CallExpr)
		if !ok {
			return false
		}
		builder, _, _ := s.builderTarget(call)
		return builder != nil || s.names(call.Fun, "path/filepath", "Join") || s.names(call.Fun, "path", "Join")
	}
	return false
}

func (s source) assembled(n ast.Node, parents []ast.Node) int {
	if s.serializedText() {
		return 0
	}
	if call, ok := n.(*ast.CallExpr); ok && !s.joinsText(call) {
		return s.builderMessage(call)
	}
	if !s.joinsText(n) || s.nestedJoin(parents) {
		return 0
	}
	var parts messageParts
	parts.collect(s, n)
	if parts.sentence() {
		return 1
	}
	return 0
}

func (s source) serializedText() bool {
	switch s.path {
	case "figure/engine_script.go":
		return s.owner == "loadModule" || s.owner == "mermaidOptions" || s.owner == "nomnomlTheme"
	case "document/code/diff.go":
		return s.owner == "File.Patch"
	case "panel/changes.go":
		return s.owner == "formatDiffQuote"
	}
	return false
}

type messageParts struct {
	words    strings.Builder
	variable bool
}

func (p *messageParts) sentence() bool {
	return p.variable && authoredText(p.words.String())
}

func (p *messageParts) collect(s source, n ast.Node) {
	switch term := n.(type) {
	case *ast.BasicLit:
		p.words.WriteString(literalText(term))
	case *ast.Ident:
		value := s.lookup(term.Name)
		p.words.WriteString(value.text)
		p.variable = p.variable || !value.constant
	default:
		if s.joinsText(n) {
			p.collectJoin(s, n)
		} else {
			p.variable = true
		}
	}
}

func (p *messageParts) collectJoin(s source, n ast.Node) {
	switch x := n.(type) {
	case *ast.AssignStmt:
		p.variable = true
		p.collect(s, ast.Unparen(x.Lhs[0]))
		p.collect(s, ast.Unparen(x.Rhs[0]))
	case *ast.BinaryExpr:
		p.collect(s, ast.Unparen(x.X))
		p.collect(s, ast.Unparen(x.Y))
	case *ast.CallExpr:
		p.collectCall(s, x)
	}
}

func (p *messageParts) collectCall(s source, x *ast.CallExpr) {
	if template, pairs, ok := s.replaceTemplate(x); ok {
		p.words.WriteString(template)
		p.variable = p.variable || len(pairs) == 0
		for i := 1; i < len(pairs); i += 2 {
			p.collect(s, ast.Unparen(pairs[i]))
		}
		return
	}
	if s.names(x.Fun, "strings", "Join") && len(x.Args) == 2 {
		p.collectList(s, x.Args[0], x.Args[1])
		return
	}
	for _, arg := range x.Args {
		p.collect(s, ast.Unparen(arg))
	}
}

func (p *messageParts) collectList(s source, list, separator ast.Expr) {
	items, _ := ast.Unparen(list).(*ast.CompositeLit)
	name, named := ast.Unparen(list).(*ast.Ident)
	if named {
		items = s.lookup(name.Name).list
	}
	if items == nil {
		p.collect(s, ast.Unparen(separator))
		p.variable = true
		return
	}
	for i, item := range items.Elts {
		if i != 0 {
			p.collect(s, ast.Unparen(separator))
		}
		part := ast.Unparen(item)
		if named && s.joinsText(part) {
			p.variable = true
			continue
		}
		p.collect(s, part)
	}
}

func (s source) builderTarget(call *ast.CallExpr) (*messageParts, string, []ast.Expr) {
	if kind := s.formattedKind(call); kind != "" && len(call.Args) > 0 {
		return s.builderOf(call.Args[0]), kind, call.Args[1:]
	}
	if method, ok := call.Fun.(*ast.SelectorExpr); ok {
		switch method.Sel.Name {
		case "WriteString", "WriteByte", "WriteRune", "Reset":
			return s.builderOf(method.X), method.Sel.Name, call.Args
		}
	}
	return nil, "", nil
}

func (s source) builderMessage(call *ast.CallExpr) int {
	p, method, args := s.builderTarget(call)
	if p == nil {
		return 0
	}
	if method == "Reset" {
		*p = messageParts{}
		return 0
	}
	alreadyCounted := p.sentence()
	count := p.writeParts(s, method, args)
	if p.sentence() {
		count++
	}
	if alreadyCounted {
		count--
	}
	return max(0, count)
}

func (p *messageParts) writeParts(s source, method string, args []ast.Expr) int {
	if method == "Fprintf" && len(args) > 0 {
		if format, ok := s.staticText(args[0]); ok {
			return p.formattedLines(s, format, args[1:])
		}
	}
	count := 0
	for i, arg := range args {
		if i > 0 && method == "Fprintln" {
			p.words.WriteByte(' ')
		}
		count += p.writeArgument(s, ast.Unparen(arg))
	}
	if method == "Fprintln" {
		count += p.writeLiteral("\n")
	}
	return count
}

func (s source) staticText(expr ast.Expr) (string, bool) {
	switch arg := ast.Unparen(expr).(type) {
	case *ast.BasicLit:
		if arg.Kind == token.STRING || arg.Kind == token.CHAR {
			text, err := strconv.Unquote(arg.Value)
			return text, err == nil
		}
	case *ast.Ident:
		value := s.lookup(arg.Name)
		return value.text, value.constant
	}
	return "", false
}

func (p *messageParts) writeArgument(s source, arg ast.Expr) int {
	if text, ok := s.staticText(arg); ok {
		return p.writeLiteral(text)
	}
	if call, ok := ast.Unparen(arg).(*ast.CallExpr); ok {
		if s.names(call.Fun, "fmt", "Sprintf") && len(call.Args) > 0 {
			if format, ok := s.staticText(call.Args[0]); ok {
				return p.formattedLines(s, format, call.Args[1:])
			}
		}
		if template, pairs, ok := s.replaceTemplate(call); ok {
			if count, ok := p.templateLines(s, template, pairs); ok {
				return count
			}
		}
	}
	p.collect(s, arg)
	return 0
}

func (p *messageParts) writeLiteral(text string) int {
	count := 0
	for {
		line, rest, newline := strings.Cut(text, "\n")
		p.words.WriteString(strings.TrimSuffix(line, "\r"))
		if !newline {
			return count
		}
		if p.sentence() {
			count++
		}
		*p = messageParts{}
		text = rest
	}
}

func (p *messageParts) formattedLines(s source, format string, args []ast.Expr) int {
	count, start, operand := 0, 0, 0
	for _, bounds := range formatVerb.FindAllStringIndex(format, -1) {
		verb := format[bounds[0]:bounds[1]]
		count += p.writeLiteral(format[start:bounds[1]])
		start = bounds[1]
		if strings.HasSuffix(verb, "%") {
			continue
		}
		operand += strings.Count(verb, "*")
		if operand < len(args) {
			count += p.writeArgument(s, ast.Unparen(args[operand]))
		}
		operand++
	}
	return count + p.writeLiteral(format[start:])
}

func (p *messageParts) templateLines(s source, template string, pairs []ast.Expr) (int, bool) {
	olds, ok := s.replacedOlds(pairs)
	if !ok {
		return 0, false
	}
	count := 0
	for {
		at, pick := firstOld(template, olds)
		count += p.writeLiteral(template[:at])
		if pick < 0 {
			return count, true
		}
		count += p.writeArgument(s, ast.Unparen(pairs[2*pick+1]))
		template = template[at+len(olds[pick]):]
	}
}

func (s source) replacedOlds(pairs []ast.Expr) ([]string, bool) {
	olds := make([]string, len(pairs)/2)
	for i := range olds {
		old, ok := s.staticText(pairs[2*i])
		if !ok || old == "" {
			return nil, false
		}
		olds[i] = old
	}
	return olds, len(olds) > 0
}

func firstOld(template string, olds []string) (int, int) {
	at, pick := len(template), -1
	for i, old := range olds {
		if j := strings.Index(template, old); j >= 0 && j < at {
			at, pick = j, i
		}
	}
	return at, pick
}

func (s source) builderOf(expr ast.Expr) *messageParts {
	for {
		switch x := ast.Unparen(expr).(type) {
		case *ast.Ident:
			return s.lookup(x.Name).builder
		case *ast.UnaryExpr:
			if x.Op != token.AND {
				return nil
			}
			expr = x.X
		case *ast.StarExpr:
			expr = x.X
		default:
			return nil
		}
	}
}

func (s source) formattedKind(call *ast.CallExpr) string {
	for _, name := range []string{"Fprintf", "Fprint", "Fprintln"} {
		if s.names(call.Fun, "fmt", name) {
			return name
		}
	}
	return ""
}
