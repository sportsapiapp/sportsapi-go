package gen

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// skippedTags have no generated service: stream.ticket is called by the hand-written stream
// client (Client.Stream), and a Stream service field would clash with that method.
var skippedTags = map[string]bool{"stream": true}

// endedOn finds the end of a product in its operations' summaries ("Premium odds ended on 27 December 2026.").
var endedOn = regexp.MustCompile(`\bended on (\d{1,2} \w+ \d{4})`)

// endedNote is what a service's comment says when its operations' product has ended, else nothing.
func endedNote(summary string) string {
	if m := endedOn.FindStringSubmatch(summary); m != nil {
		return "; ended " + m[1]
	}
	return ""
}

// Generate returns every generated file by name, LockFile included; lockJSON is the LockFile as it is (nil when there
// is none yet).
func Generate(specJSON, lockJSON []byte) (map[string][]byte, error) {
	spec, err := Parse(specJSON)
	if err != nil {
		return nil, err
	}
	pl, err := parseLock(lockJSON)
	if err != nil {
		return nil, err
	}
	t := &typer{spec: spec, names: map[string]bool{}, lock: pl}
	files := map[string]*file{}

	types := newFile()
	t.out = types
	for _, name := range spec.SchemaOrder {
		if skippedSchemas[name] {
			continue
		}
		if err := t.emitComponent(name, spec.Schemas[name]); err != nil {
			return nil, err
		}
	}
	files["types_gen.go"] = types

	frames, err := frameFile(spec)
	if err != nil {
		return nil, err
	}
	files["frames_gen.go"] = frames

	var tags []string
	var opEntries []string
	byTag := map[string]*file{}
	for _, op := range spec.Ops {
		tag, action, ok := strings.Cut(op.OperationID, ".")
		if !ok {
			return nil, fmt.Errorf("%s %s: operationId %q is not <tag>.<action>", op.method, op.path, op.OperationID)
		}
		if skippedTags[tag] {
			continue
		}
		f := byTag[tag]
		if f == nil {
			f = newFile()
			f.imports["context"] = true
			byTag[tag] = f
			tags = append(tags, tag)
			f.add(fmt.Sprintf("// %sService holds the %s operations (client.%s)%s.\ntype %sService struct{ c *Client }\n", pascal(tag), tag, pascal(tag), endedNote(op.Summary), pascal(tag)))
		}
		t.out = f
		entry, err := t.emitOperation(op, tag, action)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", op.OperationID, err)
		}
		opEntries = append(opEntries, entry)
	}
	for _, tag := range tags {
		files[strings.ToLower(pascal(tag))+"_gen.go"] = byTag[tag]
	}

	svc := newFile()
	var fields, inits []string
	for _, tag := range tags {
		fields = append(fields, fmt.Sprintf("%s *%sService", pascal(tag), pascal(tag)))
		inits = append(inits, fmt.Sprintf("%s: &%sService{c: c},", pascal(tag), pascal(tag)))
	}
	svc.add("// services are the Client's operation groups, one per tag.\ntype services struct {\n" + strings.Join(fields, "\n") + "\n}\n")
	svc.add("func newServices(c *Client) services {\nreturn services{\n" + strings.Join(inits, "\n") + "\n}\n}\n")
	files["services_gen.go"] = svc

	ops := newFile()
	ops.add("// Operations lists every operation of the API (but stream.ticket, which Client.Stream calls), in the document's order.\nvar Operations = []Operation{\n" + strings.Join(opEntries, "\n") + "\n}\n")
	files["operations_gen.go"] = ops

	out := map[string][]byte{}
	if out[LockFile], err = pl.render(); err != nil {
		return nil, err
	}
	for name, f := range files {
		b, err := f.render()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = b
	}
	return out, nil
}

// frameFile maps each WebSocket frame type (a Ws* schema with a const "type") to its struct.
func frameFile(spec *Spec) (*file, error) {
	f := newFile()
	f.imports["encoding/json"] = true
	var cases, names []string
	for _, name := range spec.SchemaOrder {
		s := spec.Schemas[name]
		if !strings.HasPrefix(name, "Ws") || s.Type != "object" {
			continue
		}
		tp := s.Properties["type"]
		if tp == nil || tp.Const == nil {
			continue
		}
		v := fmt.Sprint(tp.Const)
		names = append(names, fmt.Sprintf("%q", v))
		cases = append(cases, fmt.Sprintf("case %q:\nvar v %s\nerr := json.Unmarshal(raw, &v)\nreturn &v, err", v, name))
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no Ws* frame schemas")
	}
	f.add("// FrameTypes lists every frame type the server sends.\nvar FrameTypes = []string{" + strings.Join(names, ", ") + "}\n")
	f.add("// decodeFrame decodes a server frame into its generated type (*WsDelta, …); nil for an unknown type.\nfunc decodeFrame(frameType string, raw []byte) (any, error) {\nswitch frameType {\n" + strings.Join(cases, "\n") + "\n}\nreturn nil, nil\n}\n")
	return f, nil
}

type param struct {
	p        Parameter
	field    string
	goType   string // without pointer
	enum     []string
	scalar   string // integer, number, string, boolean
	inBody   bool
	required bool
	plain    bool // optional now, published as required: a plain field still, its zero value not sent
}

func (t *typer) scalarParam(p Parameter) (param, error) {
	s := t.resolve(p.Schema)
	out := param{p: p, field: fieldName(p.Name), required: p.Required, plain: p.WasRequired && !p.Required}
	if s == nil {
		return out, fmt.Errorf("parameter %s: no schema", p.Name)
	}
	out.scalar = s.Type
	switch s.Type {
	case "integer":
		out.goType = "int64"
	case "number":
		out.goType = "float64"
	case "boolean":
		out.goType = "bool"
	case "string":
		out.goType = "string"
		for _, e := range s.Enum {
			out.enum = append(out.enum, fmt.Sprint(e))
		}
	default:
		return out, fmt.Errorf("parameter %s: unsupported type %q", p.Name, s.Type)
	}
	return out, nil
}

// emitOperation writes the method (and its Params / Meta types, and its …Pages iterator) into
// the tag's file and returns the operation's Operations entry.
func (t *typer) emitOperation(op *Op, tag, action string) (string, error) {
	svc, act := pascal(tag)+"Service", pascal(action)
	base := pascal(tag) + pascal(action)
	ok, err := op.success()
	if err != nil {
		return "", err
	}
	dataSchema := ok.Properties["data"]
	metaSchema := ok.Properties["meta"]
	if dataSchema == nil {
		return "", fmt.Errorf("no data in the answer")
	}
	dataType, dataNull, err := t.goType(dataSchema, base+"Data")
	if err != nil {
		return "", err
	}
	dataType = ptrIf(dataType, dataNull)

	// Meta: every documented key, all optional.
	metaName := base + "Meta"
	meta := &Schema{Type: "object", Properties: map[string]*Schema{}, Description: "is the meta of " + op.OperationID + "."}
	if metaSchema != nil {
		meta.Properties, meta.propOrder = metaSchema.Properties, metaSchema.propOrder
	}
	if len(meta.propOrder) == 0 {
		if err := t.claim(metaName); err != nil {
			return "", err
		}
		t.out.add(fmt.Sprintf("// %s is the meta of %s (no documented keys).\ntype %s struct{}\n", metaName, op.OperationID, metaName))
	} else if err := t.emitStruct(metaName, meta); err != nil {
		return "", err
	}
	hasNext := metaSchema != nil && metaSchema.Properties["hasNextPage"] != nil

	// Parameters: path ones in path order, then query, then body.
	var pathParams, queryParams []param
	for _, p := range op.Parameters {
		sp, err := t.scalarParam(p)
		if err != nil {
			return "", err
		}
		if p.In == "path" {
			pathParams = append(pathParams, sp)
		} else {
			queryParams = append(queryParams, sp)
		}
	}
	sort.SliceStable(pathParams, func(i, j int) bool {
		return strings.Index(op.path, "{"+pathParams[i].p.Name+"}") < strings.Index(op.path, "{"+pathParams[j].p.Name+"}")
	})
	if b := op.body(); b != nil {
		for _, name := range b.propOrder {
			ps := b.Properties[name]
			sp, err := t.scalarParam(Parameter{Name: name, In: "body", Required: b.isRequired(name), Description: ps.Description, Schema: ps})
			if err != nil {
				return "", err
			}
			sp.inBody = true
			queryParams = append(queryParams, sp)
		}
	}
	paged := hasNext && func() bool {
		for _, q := range queryParams {
			if q.p.Name == "page" && q.scalar == "integer" {
				return true
			}
		}
		return false
	}()

	paramsName := base + "Params"
	t.lock.note(op.OperationID, len(queryParams) > 0)
	// An operation once published without parameters keeps that call form: optional ones come variadic (lock.go).
	variadic := len(queryParams) > 0 && t.lock.keepsCallForm(op.OperationID)
	for _, q := range queryParams {
		variadic = variadic && !q.required
	}
	pv := "params" // the params variable in the method's body
	if len(queryParams) > 0 {
		if err := t.claim(paramsName); err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "// %s are the parameters of %s.%s(): required ones are plain fields, optional ones pointers (Ptr).\ntype %s struct {\n", paramsName, pascal(tag), act, paramsName)
		for _, q := range queryParams {
			desc := q.p.Description
			if len(q.enum) > 0 {
				desc += " One of: " + strings.Join(q.enum, ", ") + "."
			}
			if q.p.Schema.Default != nil {
				desc += fmt.Sprintf(" Default %v.", q.p.Schema.Default)
			}
			if q.required {
				desc += " Required."
			}
			if q.plain {
				desc += " Left at its zero value it is not sent."
			}
			b.WriteString(comment("", desc))
			typ := q.goType
			tag := `json:"-"`
			if q.inBody {
				tag = fmt.Sprintf(`json:"%s"`, q.p.Name)
			}
			if !q.required && !q.plain {
				typ = "*" + typ
				if q.inBody {
					tag = fmt.Sprintf(`json:"%s,omitempty"`, q.p.Name)
				}
			}
			fmt.Fprintf(&b, "%s %s `%s`\n", q.field, typ, tag)
		}
		b.WriteString("}\n")
		t.out.add(b.String())
	}

	// The method.
	args := []string{"ctx context.Context"}
	callArgs := []string{"ctx"}
	for _, p := range pathParams {
		args = append(args, fmt.Sprintf("%s %s", goIdent(p.p.Name), p.goType))
		callArgs = append(callArgs, goIdent(p.p.Name))
	}
	pagesArgs := append([]string{}, args...)
	if len(queryParams) > 0 {
		pagesArgs = append(pagesArgs, "params *"+paramsName)
		if variadic {
			args = append(args, "params ...*"+paramsName)
		} else {
			args = append(args, "params *"+paramsName)
		}
	}
	resp := fmt.Sprintf("*Response[%s, %s]", dataType, metaName)
	path := strconv.Quote(op.path)
	for _, p := range pathParams {
		conv := "pInt"
		if p.goType == "string" {
			conv = "pStr"
		}
		path = strings.Replace(path, "{"+p.p.Name+"}", `" + `+conv+"("+goIdent(p.p.Name)+`) + "`, 1)
	}
	path = strings.TrimSuffix(strings.TrimPrefix(path, `"" + `), ` + ""`)
	method := strings.ToUpper(op.method)

	var body strings.Builder
	summary := op.Summary + "\n\n" + method + " " + op.path + " (" + op.OperationID + ")."
	if variadic {
		summary += "\n\nparams is variadic only so the call published without it still compiles: the first given is used, any further one is ignored."
	}
	fmt.Fprintf(&body, "%s", comment(act, summary))
	fmt.Fprintf(&body, "func (s *%s) %s(%s) (%s, error) {\n", svc, act, strings.Join(args, ", "), resp)
	reqBody := ""
	if variadic {
		pv = "p"
		body.WriteString("p := firstParams(params)\n")
	}
	if len(queryParams) > 0 {
		var firstRequired string
		for _, q := range queryParams {
			if q.required {
				firstRequired = q.p.Name
				break
			}
		}
		if firstRequired != "" {
			fmt.Fprintf(&body, "if params == nil {\nreturn nil, missing(%q, %q)\n}\n", op.OperationID, firstRequired)
		} else {
			fmt.Fprintf(&body, "if %s == nil {\n%s = &%s{}\n}\n", pv, pv, paramsName)
		}
		var hasQuery bool
		for _, q := range queryParams {
			if !q.inBody {
				hasQuery = true
			} else {
				reqBody = ", body: " + pv
			}
		}
		if hasQuery {
			t.out.imports["net/url"] = true
			body.WriteString("q := url.Values{}\n")
			for _, q := range queryParams {
				if q.inBody {
					continue
				}
				fn := "qSet"
				switch {
				case q.required:
					fmt.Fprintf(&body, "%s(q, %q, %s.%s)\n", fn, q.p.Name, pv, q.field)
				case q.plain:
					zero := map[string]string{"string": `""`, "bool": "false"}[q.goType]
					if zero == "" {
						zero = "0"
					}
					fmt.Fprintf(&body, "if %s.%s != %s {\n%s(q, %q, %s.%s)\n}\n", pv, q.field, zero, fn, q.p.Name, pv, q.field)
				default:
					fmt.Fprintf(&body, "if %s.%s != nil {\n%s(q, %q, *%s.%s)\n}\n", pv, q.field, fn, q.p.Name, pv, q.field)
				}
			}
			reqBody = ", query: q" + reqBody
		}
	}
	fmt.Fprintf(&body, "return call[%s, %s](ctx, s.c, request{method: %q, path: %s%s})\n}\n", dataType, metaName, method, path, reqBody)
	t.out.add(body.String())

	if paged {
		t.out.imports["iter"] = true
		var b strings.Builder
		fmt.Fprintf(&b, "// %sPages iterates %s page by page from params.Page (default 0) until meta.hasNextPage is false; break out of the loop to stop sooner.\n", act, act)
		fmt.Fprintf(&b, "func (s *%s) %sPages(%s) iterSeq[%s] {\n", svc, act, strings.Join(pagesArgs, ", "), resp)
		fmt.Fprintf(&b, "var p %s\nif params != nil {\np = *params\n}\nstart := int64(0)\nif p.Page != nil {\nstart = *p.Page\n}\n", paramsName)
		cursored := false
		for _, q := range queryParams {
			if q.p.Name == "cursor" && !q.inBody {
				cursored = true
			}
		}
		if cursored {
			// An operation with a cursor (fixtures.list, 2026-11-23): each next page follows meta.nextCursor, which pins
			// what was served, instead of a page offset the server's list may have shifted under.
			fmt.Fprintf(&b, "return cursorPages(ctx, start, p.Cursor, func(ctx context.Context, page *int64, cursor *string) (%s, error) {\npp := p\npp.Page, pp.Cursor = page, cursor\nreturn s.%s(%s, &pp)\n}, func(m %s) (bool, *string) { return m.HasNextPage != nil && *m.HasNextPage, m.NextCursor })\n}\n", resp, act, strings.Join(callArgs, ", "), metaName)
		} else {
			fmt.Fprintf(&b, "return pages(ctx, start, func(ctx context.Context, page int64) (%s, error) {\npp := p\npp.Page = &page\nreturn s.%s(%s, &pp)\n}, func(m %s) bool { return m.HasNextPage != nil && *m.HasNextPage })\n}\n", resp, act, strings.Join(callArgs, ", "), metaName)
		}
		t.out.add(strings.ReplaceAll(b.String(), "iterSeq["+resp+"]", "iter.Seq2["+resp+", error]"))
	}

	return operationEntry(op, tag, action, method, paged, append(append([]param{}, pathParams...), queryParams...)), nil
}

// goIdent is a parameter name as a Go identifier (unexported).
func goIdent(name string) string {
	switch name {
	case "type", "range", "func", "default":
		return name + "_"
	}
	if strings.HasSuffix(name, "Id") {
		return strings.TrimSuffix(name, "Id") + "ID"
	}
	return name
}
