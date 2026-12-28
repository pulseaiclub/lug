package parser

// Type annotation grammar:
//
//	Type        ::= [ '|' | '&' ] SimpleType { '|' SimpleType | '&' SimpleType | '?' }
//	SimpleType  ::= 'nil' | 'true' | 'false' | String | 'typeof' '(' expr ')'
//	              | Name['.'Name]['<' args '>'] | TableType | FunctionType
//	FunctionType::= ['<' vars '>'] '(' [TypeList] ')' '->' ReturnType
//	ReturnType  ::= Type | TypePack | '(' [TypeList] ')'
//	TypePack    ::= '...' Type | Name '...'
//
// `|` and `&` do not nest (mixing needs parentheses), `?` is a
// postfix that unions the type with nil, and `->` binds looser than both: it
// only appears inside function types, whose return side re-enters ReturnType,
// which is what makes `(A) -> (B) -> C` right-associative.

import (
	"github.com/pulseaiclub/lug/internal/ast"
	"github.com/pulseaiclub/lug/internal/lexer"
)

// parseType parses a type annotation, including union / intersection / `?`
// suffixes and an optional leading `|` or `&`.
func (p *parser) parseType() ast.Type {
	line := p.tok.Line
	var first ast.Type
	if !p.check(lexer.BOR) && !p.check(lexer.BAND) {
		first = p.parseSimpleType()
	}
	return p.parseTypeSuffix(first, line)
}

func (p *parser) parseTypeSuffix(first ast.Type, line int) ast.Type {
	var parts []ast.Type
	if first != nil {
		parts = append(parts, first)
	}
	isUnion, isInter := false, false
	for {
		switch {
		case p.check(lexer.BOR):
			if isInter {
				p.errorf("mixing union and intersection types is not allowed; wrap parts in parentheses")
			}
			isUnion = true
			p.next()
			parts = append(parts, p.parseSimpleType())
		case p.check(lexer.BAND):
			if isUnion {
				p.errorf("mixing union and intersection types is not allowed; wrap parts in parentheses")
			}
			isInter = true
			p.next()
			parts = append(parts, p.parseSimpleType())
		case p.check(lexer.QUESTION):
			if len(parts) == 0 {
				p.errorf("type expected near '?'")
			}
			isUnion = true
			qline := p.tok.Line
			p.next()
			parts = append(parts, &ast.TypeNil{Line: qline})
		default:
			switch {
			case len(parts) == 1 && !isUnion && !isInter:
				return parts[0]
			case isUnion:
				return &ast.TypeUnion{Line: line, Parts: parts}
			case isInter:
				return &ast.TypeInter{Line: line, Parts: parts}
			default:
				p.errorf("type expected near '%s'", p.tokText())
				return nil
			}
		}
	}
}

// parseSimpleType parses one type atom: a name, a literal, a table, a
// parenthesized type or a function type.
func (p *parser) parseSimpleType() ast.Type {
	line := p.tok.Line
	switch p.tok.Type {
	case lexer.NIL:
		p.next()
		return &ast.TypeNil{Line: line}
	case lexer.TRUE, lexer.FALSE:
		t := &ast.TypeBool{Line: line, Val: p.tok.Type == lexer.TRUE}
		p.next()
		return t
	case lexer.STRING:
		t := &ast.TypeStr{Line: line, Val: p.tok.Str}
		p.next()
		return t
	case lexer.NAME:
		// typeof(expr) is a name followed by a call; a bare `typeof` is an
		// ordinary type reference.
		if p.tok.Str == "typeof" && p.peek().Type == lexer.LPAREN {
			p.next()
			p.next()
			e := p.parseExpr()
			p.expect(lexer.RPAREN)
			return &ast.TypeOf{Line: line, Expr: e}
		}
		return p.parseTypeRef(line)
	case lexer.LBRACE:
		return p.parseTableType(line)
	case lexer.LT, lexer.LPAREN:
		return p.parseFunctionType(line)
	}
	p.errorf("type expected near '%s'", p.tokText())
	return nil
}

// parseTypeRef parses `Name['.'Name]...['<' args '>']`. `any`,
// `unknown`, `never` and primitive names are plain references; the checker
// resolves them from scope.
func (p *parser) parseTypeRef(line int) ast.Type {
	ref := &ast.TypeRef{Line: line, Name: p.expectName()}
	for p.accept(lexer.DOT) {
		part := p.expectName()
		if ref.Prefix == "" {
			ref.Prefix = ref.Name
		} else {
			ref.Prefix += "." + ref.Name
		}
		ref.Name = part
	}
	if p.check(lexer.LT) {
		p.next()
		ref.Args = append(ref.Args, p.parseTypeArg())
		for p.accept(lexer.COMMA) {
			if p.check(lexer.GT) {
				p.errorf("type expected after ','")
			}
			ref.Args = append(ref.Args, p.parseTypeArg())
		}
		p.expect(lexer.GT)
	}
	return ref
}

// parseTypeArg parses one type argument of a generic instantiation: a type,
// `...T` or a generic pack `a...`.
func (p *parser) parseTypeArg() ast.Type {
	if p.check(lexer.VARARG) {
		return p.parseTypePack()
	}
	return p.parseType()
}

// parseTypePack parses `...T` or a generic pack `a...`.
func (p *parser) parseTypePack() ast.Type {
	line := p.tok.Line
	if p.check(lexer.VARARG) {
		p.next()
		return &ast.TypeVariadic{Line: line, Type: p.parseType()}
	}
	// `a...`: a name whose lookahead is `...`
	name := p.expectName()
	p.expect(lexer.VARARG)
	return &ast.TypeRef{Line: line, Name: name, Pack: true}
}

// parseTableType parses `{ ... }`: named fields, at most one indexer, or the
// `{T}` array sugar (an indexer keyed by number).
func (p *parser) parseTableType(line int) ast.Type {
	p.expect(lexer.LBRACE)
	t := &ast.TypeTable{Line: line}
	for !p.check(lexer.RBRACE) {
		switch {
		case p.check(lexer.LBRACK) && p.peek().Type == lexer.STRING:
			// ["key"]: T is a named field with a literal key
			p.next()
			key := p.tok.Str
			p.next()
			p.expect(lexer.RBRACK)
			p.expect(lexer.COLON)
			t.Props = append(t.Props, ast.TypeProp{Name: key, Type: p.parseType()})
		case p.check(lexer.LBRACK):
			if t.Indexer != nil {
				p.errorf("cannot have more than one table indexer")
			}
			p.next()
			key := p.parseType()
			p.expect(lexer.RBRACK)
			p.expect(lexer.COLON)
			t.Indexer = &ast.TypeIndexer{Key: key, Val: p.parseType()}
		case p.check(lexer.NAME) && p.peek().Type == lexer.COLON:
			name := p.expectName()
			p.next() // :
			t.Props = append(t.Props, ast.TypeProp{Name: name, Type: p.parseType()})
		case len(t.Props) == 0 && t.Indexer == nil:
			// {T} — array-like sugar for {[number]: T}
			val := p.parseType()
			t.Indexer = &ast.TypeIndexer{Key: &ast.TypeRef{Line: line, Name: "number"}, Val: val}
			p.expect(lexer.RBRACE)
			return t
		default:
			p.errorf("table field expected near '%s'", p.tokText())
		}
		if !p.accept(lexer.COMMA) && !p.accept(lexer.SEMI) {
			break
		}
	}
	p.expect(lexer.RBRACE)
	return t
}

// parseFunctionType parses `[<vars>] '(' [TypeList] ')' '->' ReturnType`,
// or a plain parenthesized type when no `->` follows a single entry.
func (p *parser) parseFunctionType(line int) ast.Type {
	sig := &ast.TypeFunc{Line: line}
	if p.check(lexer.LT) {
		sig.Generics = p.parseGenericList(false)
	}
	p.expect(lexer.LPAREN)
	if !p.check(lexer.RPAREN) {
		sig.Params, sig.Vararg = p.parseFuncTypeParams()
	}
	p.expect(lexer.RPAREN)
	if !p.accept(lexer.ARROW) {
		if len(sig.Params) == 1 && sig.Vararg == nil && len(sig.Generics) == 0 {
			// (T) is a grouped type, not a function
			return sig.Params[0].Type
		}
		if len(sig.Params) == 0 && sig.Vararg == nil && len(sig.Generics) == 0 {
			p.errorf("expected '->' after '()' when parsing function type; did you mean 'nil'?")
		}
		p.errorf("expected '->' after function type parameters")
	}
	sig.Rets, sig.RetVararg = p.parseReturnType()
	return sig
}

// parseFuncTypeParams parses a function-type parameter list: entries of
// `name: Type` or bare `Type`, with an optional trailing type pack `...T`
// (or a generic pack `a...`).
func (p *parser) parseFuncTypeParams() ([]ast.TypedName, ast.Type) {
	var params []ast.TypedName
	for {
		if p.check(lexer.VARARG) || (p.check(lexer.NAME) && p.peek().Type == lexer.VARARG) {
			return params, p.parseTypePack()
		}
		var name string
		if p.check(lexer.NAME) && p.peek().Type == lexer.COLON {
			name = p.expectName()
			p.next() // :
		}
		params = append(params, ast.TypedName{Name: name, Type: p.parseType()})
		if !p.accept(lexer.COMMA) {
			return params, nil
		}
		if p.check(lexer.RPAREN) {
			p.errorf("type expected after ','")
		}
	}
}

// parseReturnType parses the return side of a function type or annotation.
// A parenthesized list whose entries are followed by `->` folds into a
// function type, which is what makes `(A) -> (B) -> C` right-associative
// and lets return annotations keep absorbing arrows.
func (p *parser) parseReturnType() (rets []ast.Type, retVararg ast.Type) {
	line := p.tok.Line
	if p.check(lexer.LPAREN) {
		p.next()
		var params []ast.TypedName
		var vararg ast.Type
		if !p.check(lexer.RPAREN) {
			params, vararg = p.parseFuncTypeParams()
		}
		p.expect(lexer.RPAREN)
		if p.accept(lexer.ARROW) {
			rrets, rvararg := p.parseReturnType()
			fn := &ast.TypeFunc{Line: line, Params: params, Vararg: vararg, Rets: rrets, RetVararg: rvararg}
			return []ast.Type{fn}, nil
		}
		for _, pn := range params {
			rets = append(rets, pn.Type)
		}
		return rets, vararg
	}
	if p.check(lexer.VARARG) || (p.check(lexer.NAME) && p.peek().Type == lexer.VARARG) {
		return nil, p.parseTypePack()
	}
	return []ast.Type{p.parseType()}, nil
}

// parseGenericList parses `<T, U = string, R...>`: type params first, then
// pack params. Defaults are only legal where allowDefaults holds (type
// aliases).
func (p *parser) parseGenericList(allowDefaults bool) []ast.TypeParam {
	p.expect(lexer.LT)
	var params []ast.TypeParam
	seenPack, seenDefault := false, false
	for {
		tp := ast.TypeParam{Name: p.expectName()}
		if p.check(lexer.VARARG) {
			p.next()
			tp.Pack = true
		} else if seenPack {
			p.errorf("generic types come before generic type packs")
		}
		if p.check(lexer.ASSIGN) {
			if !allowDefaults {
				p.errorf("generic type parameters cannot have default values here")
			}
			p.next()
			seenDefault = true
			if tp.Pack {
				if p.check(lexer.VARARG) || p.check(lexer.LPAREN) ||
					(p.check(lexer.NAME) && p.peek().Type == lexer.VARARG) {
					tp.Default = p.parsePackDefault()
				} else {
					p.errorf("expected type pack after '='")
				}
			} else {
				tp.Default = p.parseType()
			}
		} else if seenDefault {
			p.errorf("types with default values must come after all types without them")
		}
		params = append(params, tp)
		if !p.accept(lexer.COMMA) {
			break
		}
	}
	p.expect(lexer.GT)
	return params
}

// parsePackDefault parses the default of a generic pack: `...T`, `a...` or
// an explicit pack `(T1, T2)`.
func (p *parser) parsePackDefault() ast.Type {
	if p.check(lexer.VARARG) || (p.check(lexer.NAME) && p.peek().Type == lexer.VARARG) {
		return p.parseTypePack()
	}
	line := p.tok.Line
	p.expect(lexer.LPAREN)
	pk := &ast.TypePackLit{Line: line}
	for !p.check(lexer.RPAREN) {
		if p.check(lexer.VARARG) {
			p.next()
			pk.Vararg = p.parseType()
			break
		}
		pk.Elems = append(pk.Elems, p.parseType())
		if !p.accept(lexer.COMMA) {
			break
		}
	}
	p.expect(lexer.RPAREN)
	return pk
}
