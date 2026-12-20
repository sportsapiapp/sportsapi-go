package gen

import (
	"fmt"
	"strings"
)

// operationEntry is an operation's line in the Operations table.
func operationEntry(op *Op, tag, action, method string, paged bool, params []param) string {
	var e strings.Builder
	fmt.Fprintf(&e, "{ID: %q, Tag: %q, Action: %q, Method: %q, Path: %q, Summary: %q, Paged: %v", op.OperationID, tag, action, method, op.path, op.Summary, paged)
	if len(op.Plans) > 0 {
		fmt.Fprintf(&e, ", Plans: %#v", op.Plans)
	}
	e.WriteString(", Params: []Param{")
	for _, p := range params {
		in := p.p.In
		def := ""
		if p.p.Schema.Default != nil {
			def = fmt.Sprint(p.p.Schema.Default)
		}
		fmt.Fprintf(&e, "{Name: %q, In: %q, Type: %q, Required: %v", p.p.Name, in, p.scalar, p.required || in == "path")
		if len(p.enum) > 0 {
			fmt.Fprintf(&e, ", Enum: %#v", p.enum)
		}
		if def != "" {
			fmt.Fprintf(&e, ", Default: %q", def)
		}
		fmt.Fprintf(&e, ", Description: %q},", strings.TrimSpace(p.p.Description))
	}
	e.WriteString("}},")
	return e.String()
}
