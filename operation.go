package sportsapi

import (
	"context"
	"fmt"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Operation describes one API operation (generated: Operations). The CLI builds its commands
// from this table; Call sends any of them.
type Operation struct {
	// ID is the permanent operationId, "<tag>.<action>" (fixtures.lineups).
	ID      string
	Tag     string
	Action  string
	Method  string // GET or POST
	Path    string // with {placeholders}
	Summary string
	Params  []Param
	// Paged operations take a page query parameter and answer meta.hasNextPage.
	Paged bool
	// Plans lists the plans with access when the operation is not on every plan (pro, business).
	Plans []string
}

// Param is one parameter of an Operation.
type Param struct {
	Name        string
	In          string // path, query or body
	Type        string // integer, number, string or boolean
	Required    bool
	Enum        []string
	Default     string
	Description string
}

// Param returns the named parameter.
func (o Operation) Param(name string) (Param, bool) {
	for _, p := range o.Params {
		if p.Name == name {
			return p, true
		}
	}
	return Param{}, false
}

// OperationByID returns the operation with that operationId.
func OperationByID(id string) (Operation, bool) {
	for _, o := range Operations {
		if o.ID == id {
			return o, true
		}
	}
	return Operation{}, false
}

// Call sends op with its parameters as strings (path, query and body alike), checking required
// parameters, types and enum values first. The answer is returned unparsed.
func (c *Client) Call(ctx context.Context, op Operation, args map[string]string) (*RawResponse, error) {
	for name := range args {
		if _, ok := op.Param(name); !ok {
			return nil, fmt.Errorf("sportsapi: %s has no parameter %q", op.ID, name)
		}
	}
	path := op.Path
	query := url.Values{}
	body := map[string]any{}
	for _, p := range op.Params {
		v, ok := args[p.Name]
		if !ok {
			if p.Required {
				return nil, fmt.Errorf("sportsapi: %s: %s is required", op.ID, p.Name)
			}
			continue
		}
		typed, err := p.parse(v)
		if err != nil {
			return nil, fmt.Errorf("sportsapi: %s: %w", op.ID, err)
		}
		switch p.In {
		case "path":
			path = strings.Replace(path, "{"+p.Name+"}", url.PathEscape(v), 1)
		case "query":
			query.Set(p.Name, v)
		case "body":
			body[p.Name] = typed
		}
	}
	r := request{method: op.Method, path: path, query: query}
	if op.Method == http.MethodPost && len(body) > 0 {
		r.body = body
	}
	return c.do(ctx, r)
}

// parse checks v against the parameter's type and enum and returns it as a JSON value.
func (p Param) parse(v string) (any, error) {
	if len(p.Enum) > 0 && !slices.Contains(p.Enum, v) {
		return nil, fmt.Errorf("%s: %q is not one of %s", p.Name, v, strings.Join(p.Enum, ", "))
	}
	switch p.Type {
	case "integer":
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not an integer", p.Name, v)
		}
		return n, nil
	case "number":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a number", p.Name, v)
		}
		return f, nil
	case "boolean":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not true or false", p.Name, v)
		}
		return b, nil
	}
	return v, nil
}

// call is the generated methods' entry: send, then decode into the operation's types.
func call[D, M any](ctx context.Context, c *Client, r request) (*Response[D, M], error) {
	raw, err := c.do(ctx, r)
	if err != nil {
		return nil, err
	}
	return decode[D, M](raw)
}

// pages iterates a paged operation from page start until meta says there is no next page.
func pages[D, M any](ctx context.Context, start int64, fetch func(ctx context.Context, page int64) (*Response[D, M], error), hasNext func(M) bool) iter.Seq2[*Response[D, M], error] {
	return func(yield func(*Response[D, M], error) bool) {
		for page := start; ; page++ {
			res, err := fetch(ctx, page)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(res, nil) || !hasNext(res.Meta) {
				return
			}
		}
	}
}

// cursorPages is pages for an operation with a cursor: it starts from the caller's cursor, else from page start, and
// each next page follows meta.nextCursor (the next page number when there is none). A call carries a page or a cursor,
// never both: the cursor replaces the page.
func cursorPages[D, M any](ctx context.Context, start int64, from *string, fetch func(ctx context.Context, page *int64, cursor *string) (*Response[D, M], error), next func(M) (bool, *string)) iter.Seq2[*Response[D, M], error] {
	return func(yield func(*Response[D, M], error) bool) {
		cursor := from
		for page := start; ; page++ {
			at := &page
			if cursor != nil && *cursor != "" {
				at = nil
			} else {
				cursor = nil
			}
			res, err := fetch(ctx, at, cursor)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(res, nil) {
				return
			}
			var more bool
			if more, cursor = next(res.Meta); !more {
				return
			}
		}
	}
}

// qSet sets a query parameter of the generated code.
func qSet[T int64 | float64 | string | bool](q url.Values, name string, v T) {
	switch x := any(v).(type) {
	case int64:
		q.Set(name, strconv.FormatInt(x, 10))
	case float64:
		q.Set(name, strconv.FormatFloat(x, 'f', -1, 64))
	case bool:
		q.Set(name, strconv.FormatBool(x))
	case string:
		q.Set(name, x)
	}
}

func pInt(v int64) string  { return strconv.FormatInt(v, 10) }
func pStr(v string) string { return url.PathEscape(v) }

func missing(op, name string) error { return fmt.Errorf("sportsapi: %s: %s is required", op, name) }

// firstParams is the params of a method that takes them variadic (an operation published without parameters keeps
// that call form after gaining optional ones): the first given, or nil.
func firstParams[P any](params []*P) *P {
	if len(params) == 0 {
		return nil
	}
	return params[0]
}
