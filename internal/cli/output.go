package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
)

// maxTableColumns bounds a table without --fields (csv keeps every column).
const maxTableColumns = 8

type printer struct {
	a      *App
	format string
	fields []string
}

func (a *App) newPrinter() (*printer, error) {
	switch a.flags.output {
	case "json", "jsonl", "table", "csv":
	default:
		return nil, usageErrorf("--output must be json, jsonl, table or csv")
	}
	p := &printer{a: a, format: a.flags.output}
	for _, f := range strings.Split(a.flags.fields, ",") {
		if f = strings.TrimSpace(f); f != "" {
			p.fields = append(p.fields, f)
		}
	}
	return p, nil
}

// line writes one compact JSON body.
func (p *printer) line(body []byte) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, body); err != nil {
		buf.Reset()
		buf.Write(bytes.TrimSpace(body))
	}
	buf.WriteByte('\n')
	_, err := p.a.Stdout.Write(buf.Bytes())
	return err
}

// answer prints one answer: --raw as received; json the envelope (or its projected rows with
// --fields); jsonl / table / csv the rows of data.
func (p *printer) answer(body []byte) error {
	if p.a.flags.raw {
		_, err := p.a.Stdout.Write(body)
		if err == nil && !bytes.HasSuffix(body, []byte("\n")) {
			_, err = io.WriteString(p.a.Stdout, "\n")
		}
		return err
	}
	if p.format == "json" && len(p.fields) == 0 {
		var v any
		if err := json.Unmarshal(body, &v); err != nil {
			return fmt.Errorf("answer is not JSON: %w", err)
		}
		return p.json(v)
	}
	return p.rows(dataRows(body))
}

// dataRows returns the rows of an answer: data's items when it is a list, else data itself.
func dataRows(body []byte) []any {
	var env struct {
		Data any `json:"data"`
	}
	if json.Unmarshal(body, &env) != nil || env.Data == nil {
		return nil
	}
	if list, ok := env.Data.([]any); ok {
		return list
	}
	return []any{env.Data}
}

func (p *printer) json(v any) error {
	var b []byte
	var err error
	if p.a.StdoutTTY {
		b, err = json.MarshalIndent(v, "", "  ")
	} else {
		b, err = json.Marshal(v)
	}
	if err != nil {
		return err
	}
	_, err = p.a.Stdout.Write(append(b, '\n'))
	return err
}

// rows prints rows in the chosen format, projected to --fields when given.
func (p *printer) rows(rows []any) error {
	if len(p.fields) > 0 && (p.format == "json" || p.format == "jsonl") {
		projected := make([]any, len(rows))
		for i, r := range rows {
			m := map[string]any{}
			for _, f := range p.fields {
				m[f] = lookup(r, f)
			}
			projected[i] = m
		}
		rows = projected
	}
	switch p.format {
	case "json":
		if rows == nil {
			rows = []any{}
		}
		return p.json(rows)
	case "jsonl":
		for _, r := range rows {
			b, err := json.Marshal(r)
			if err != nil {
				return err
			}
			if _, err := p.a.Stdout.Write(append(b, '\n')); err != nil {
				return err
			}
		}
		return nil
	}
	cols, flat := p.columns(rows)
	if p.format == "csv" {
		w := csv.NewWriter(p.a.Stdout)
		if err := w.Write(cols); err != nil {
			return err
		}
		for _, r := range flat {
			rec := make([]string, len(cols))
			for i, c := range cols {
				rec[i] = r[c]
			}
			if err := w.Write(rec); err != nil {
				return err
			}
		}
		w.Flush()
		return w.Error()
	}
	if len(p.fields) == 0 && len(cols) > maxTableColumns {
		cols = cols[:maxTableColumns]
	}
	tw := tabwriter.NewWriter(p.a.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, strings.ToUpper(strings.Join(cols, "\t")))
	for _, r := range flat {
		vals := make([]string, len(cols))
		for i, c := range cols {
			vals[i] = strings.ReplaceAll(r[c], "\t", " ")
		}
		_, _ = fmt.Fprintln(tw, strings.Join(vals, "\t"))
	}
	return tw.Flush()
}

// columns flattens rows to dotted scalar paths; the columns are --fields, else every path in
// first-seen order.
func (p *printer) columns(rows []any) ([]string, []map[string]string) {
	var cols []string
	seen := map[string]bool{}
	flat := make([]map[string]string, len(rows))
	for i, r := range rows {
		m := map[string]string{}
		var order []string
		if len(p.fields) > 0 {
			for _, f := range p.fields {
				m[f] = cell(lookup(r, f))
			}
		} else {
			flatten("", r, m, &order)
		}
		flat[i] = m
		for _, k := range order {
			if !seen[k] {
				seen[k] = true
				cols = append(cols, k)
			}
		}
	}
	if len(p.fields) > 0 {
		cols = p.fields
	}
	return cols, flat
}

func flatten(prefix string, v any, out map[string]string, order *[]string) {
	if m, ok := v.(map[string]any); ok && len(m) > 0 {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		// id, name and slug first: they say what the row is.
		sort.SliceStable(keys, func(i, j int) bool { return rank(keys[i]) < rank(keys[j]) })
		for _, k := range keys {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			flatten(path, m[k], out, order)
		}
		return
	}
	if prefix == "" {
		prefix = "value"
	}
	out[prefix] = cell(v)
	*order = append(*order, prefix)
}

func rank(k string) int {
	switch k {
	case "id":
		return 0
	case "name":
		return 1
	case "slug":
		return 2
	}
	return 3
}

// lookup follows a dotted path through objects.
func lookup(v any, path string) any {
	for _, part := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[part]
	}
	return v
}

func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	}
	b, _ := json.Marshal(v)
	return string(b)
}
